package observationservice

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/ebe542/go-screen-time/internal/control"
	"github.com/ebe542/go-screen-time/internal/managedapps"
	"github.com/ebe542/go-screen-time/internal/policy"
	"github.com/ebe542/go-screen-time/internal/storage/sqlite"
)

func TestBrokerRuleFetchFailureStopsServiceBeforeReadiness(t *testing.T) {
	configPath, dbPath, pipeName, parentPipeName := parentRuntimePaths(t, `{"children":[]}`)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	fetchErr := errors.New("broker rules unavailable")
	ready := false
	err := runWithParentPipe(ctx, configPath, dbPath, pipeName, parentPipeName,
		time.UTC, nil, func() { ready = true }, &launchControlOptions{
			brokerPipe: pipeName + "-broker",
			readBrokerRules: func(context.Context) ([]managedapps.ChildProfile, error) {
				return nil, fetchErr
			},
		})
	if !errors.Is(err, fetchErr) || ready {
		t.Fatalf("startup error = %v, ready = %t, want broker error before readiness", err, ready)
	}
}

func TestBrokerRuleModeKeepsParentReadsAndBonusWithoutRuleWrites(t *testing.T) {
	const child = "S-1-5-21-100-200-300-1001"
	registry, err := managedapps.NewRegistry([]managedapps.ChildProfile{{SID: child}})
	if err != nil {
		t.Fatal(err)
	}
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "usage.db"), time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	rules := control.NewActiveChildRules(registry, nil)
	auth := control.NewParentAuthenticator([]string{"parent"}, func(password string) bool { return password == "test" })
	session := control.NewParentSessionWithReports("parent", control.NewParentLogin(auth),
		newParentReports(time.UTC, store, rules, true))
	now := time.Now().UTC()
	if !session.Login("test", now) {
		t.Fatal("parent login failed")
	}
	if got, err := session.ChildRules(child); err != nil || got.ChildID != child {
		t.Fatalf("read child rules = %+v, error = %v", got, err)
	}
	if _, err := session.DailyUsage(child, now); err != nil {
		t.Fatalf("read daily usage: %v", err)
	}
	if err := session.GrantBonus(control.ParentBonusGrant{ChildID: child, Minutes: 1}, now); err != nil {
		t.Fatalf("grant bonus: %v", err)
	}

	_, updateErr := session.UpdateAppLimit(control.AppLimitUpdate{})
	_, resetErr := session.ResetAppLimit(control.AppLimitReset{})
	_, createErr := session.CreateChildAppRule(control.ChildAppRuleCreate{})
	_, editErr := session.EditChildAppRule(control.ChildAppRuleEdit{})
	_, deleteErr := session.DeleteChildAppRule(control.ChildAppRuleDelete{})
	for operation, err := range map[string]error{
		"app limit updates": updateErr, "app limit resets": resetErr, "app rule creation": createErr,
		"app rule editing": editErr, "app rule deletion": deleteErr,
	} {
		if err == nil || err.Error() != operation+" unavailable" {
			t.Errorf("%s error = %v, want the operation unavailable", operation, err)
		}
	}
}

func TestLoadActiveChildRulesUsesBrokerSnapshot(t *testing.T) {
	const child = "S-1-5-21-100-200-300-1001"
	const app = "writer"
	profile := func(limit time.Duration) managedapps.ChildProfile {
		return managedapps.ChildProfile{
			SID: child,
			Apps: []managedapps.App{{
				ID:              app,
				ExecutablePaths: []string{`C:\School\writer.exe`},
				Policy: &policy.AppAccessPolicy{
					AppLimit: &policy.AppDailyLimit{Limit: limit},
				},
			}},
		}
	}
	legacy, err := managedapps.NewRegistry([]managedapps.ChildProfile{profile(10 * time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "usage.db"), time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.SaveAppLimitOverride(child, app, 5*time.Minute); err != nil {
		t.Fatal(err)
	}

	fetchErr := errors.New("broker rules unavailable")
	for _, tt := range []struct {
		name    string
		fetch   func(context.Context) ([]managedapps.ChildProfile, error)
		want    time.Duration
		wantErr error
	}{
		{name: "legacy override", want: 5 * time.Minute},
		{name: "broker limit takes precedence", want: 30 * time.Minute,
			fetch: func(context.Context) ([]managedapps.ChildProfile, error) {
				return []managedapps.ChildProfile{profile(30 * time.Minute)}, nil
			}},
		{name: "broker failure aborts startup", wantErr: fetchErr,
			fetch: func(context.Context) ([]managedapps.ChildProfile, error) {
				return nil, fetchErr
			}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rules, err := loadActiveChildRules(context.Background(), legacy, store, tt.fetch)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) || rules != nil {
					t.Fatalf("rules = %v, error = %v, want the broker error without fallback", rules, err)
				}
				return
			}
			if err != nil || rules == nil {
				t.Fatalf("load active rules: %v", err)
			}
			got, ok := rules.Registry().Profile(child)
			if !ok || len(got.Apps) != 1 || got.Apps[0].Policy == nil ||
				got.Apps[0].Policy.AppLimit == nil || got.Apps[0].Policy.AppLimit.Limit != tt.want {
				t.Fatalf("profile = %+v, want writer limit %v", got, tt.want)
			}
		})
	}
}
