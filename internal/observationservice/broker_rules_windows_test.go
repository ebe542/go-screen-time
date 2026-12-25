package observationservice

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"testing"
	"time"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"

	"github.com/ebe542/go-screen-time/internal/control"
	"github.com/ebe542/go-screen-time/internal/managedapps"
	"github.com/ebe542/go-screen-time/internal/policy"
	"github.com/ebe542/go-screen-time/internal/storage/sqlite"
)

func TestParentPipeWritesBrokerAppRulesWithoutProfilesJSON(t *testing.T) {
	const child = "S-1-5-21-100-200-300-1001"
	const password = "test parent password"
	verifier, err := control.HashParentPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	parentSID, _ := testWindowsIdentity(t)
	_, dbPath, pipeName, parentPipeName := parentRuntimePaths(t, "")
	brokerRegistry, err := managedapps.NewRegistry([]managedapps.ChildProfile{{
		SID: child,
		Apps: []managedapps.App{{
			ID: "game", ExecutablePaths: []string{`C:\Games\game.exe`},
			Policy: &policy.AppAccessPolicy{AppLimit: &policy.AppDailyLimit{Limit: 10 * time.Minute}},
		}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	brokerRules := control.NewActiveChildRules(brokerRegistry, func(string, string, time.Duration) error { return nil })

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ready := make(chan struct{})
	done := make(chan struct{})
	var runErr error
	go func() {
		defer close(done)
		runErr = runWithParentPipe(ctx, "", dbPath, pipeName, parentPipeName, time.UTC,
			nil, func() { close(ready) }, &launchControlOptions{
				brokerPipe: pipeName + "-broker",
				interval:   time.Hour,
				readBrokerSettings: func(context.Context) (sqlite.ObservationSettings, error) {
					return sqlite.ObservationSettings{Parents: &sqlite.ParentSettings{
						AllowedSIDs: []string{parentSID}, PasswordVerifier: verifier,
					}}, nil
				},
				readBrokerRules: func(context.Context) ([]managedapps.ChildProfile, error) {
					profile, _ := brokerRules.Registry().Profile(child)
					return []managedapps.ChildProfile{profile}, nil
				},
				updateBrokerLimit: func(_ context.Context, update control.AppLimitUpdate) (control.ChildRules, error) {
					return brokerRules.UpdateAppLimit(update)
				},
				createBrokerApp: func(_ context.Context, request control.ChildAppRuleCreate) (control.ChildRules, error) {
					return brokerRules.CreateChildAppRule(request, func(policy.StoredAppRule) error { return nil })
				},
				editBrokerApp: func(_ context.Context, request control.ChildAppRuleEdit) (control.ChildRules, error) {
					return brokerRules.EditChildAppRule(request, func(policy.StoredAppRule) error { return nil })
				},
				deleteBrokerApp: func(_ context.Context, request control.ChildAppRuleDelete) (control.ChildRules, error) {
					return brokerRules.DeleteChildAppRule(request, func(string, string) error { return nil })
				},
			})
	}()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("service did not stop after cancellation")
		}
	}()
	select {
	case <-ready:
	case <-done:
		t.Fatalf("service stopped before readiness: %v", runErr)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	conn, err := winio.DialPipeAccessImpLevel(ctx, parentPipeName,
		windows.GENERIC_READ|windows.FILE_WRITE_DATA, winio.PipeImpLevelIdentification)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	type response struct {
		Status string              `json:"status"`
		Rules  *control.ChildRules `json:"rules"`
	}
	exchange := func(request map[string]any) response {
		t.Helper()
		payload, err := json.Marshal(request)
		if err != nil {
			t.Fatal(err)
		}
		var header [4]byte
		binary.LittleEndian.PutUint32(header[:], uint32(len(payload)))
		frame := append(header[:], payload...)
		if n, err := conn.Write(frame); err != nil || n != len(frame) {
			t.Fatalf("write request: %d bytes, %v", n, err)
		}
		if _, err := io.ReadFull(conn, header[:]); err != nil {
			t.Fatalf("read reply header: %v", err)
		}
		size := binary.LittleEndian.Uint32(header[:])
		if size == 0 || size > 64*1024 {
			t.Fatalf("invalid reply length %d", size)
		}
		payload = make([]byte, size)
		if _, err := io.ReadFull(conn, payload); err != nil {
			t.Fatalf("read reply body: %v", err)
		}
		var reply response
		if err := json.Unmarshal(payload, &reply); err != nil {
			t.Fatalf("decode reply: %v", err)
		}
		return reply
	}
	if got := exchange(map[string]any{"action": "login", "password": password}); got.Status != "ok" {
		t.Fatalf("parent login status = %q", got.Status)
	}
	read := map[string]any{"action": "child_rules", "child_id": child}
	before := exchange(read)
	if before.Status != "ok" || before.Rules == nil {
		t.Fatalf("initial rules = %+v", before)
	}
	request := map[string]any{
		"action": "update_app_limit", "child_id": child, "app_id": "game",
		"limit_minutes": 20, "expected_revision": before.Rules.Revision,
	}
	updated := exchange(request)
	if updated.Status != "ok" || updated.Rules == nil || updated.Rules.Revision == "" ||
		updated.Rules.Revision == before.Rules.Revision {
		t.Fatalf("update = %+v, want rules with a new revision", updated)
	}
	got := exchange(read)
	if got.Status != "ok" || got.Rules == nil || got.Rules.Revision != updated.Rules.Revision ||
		len(got.Rules.Apps) != 1 || got.Rules.Apps[0].Policy == nil ||
		got.Rules.Apps[0].Policy.AppLimitMinutes == nil || *got.Rules.Apps[0].Policy.AppLimitMinutes != 20 {
		t.Fatalf("active rules = %+v, want the new revision and twenty-minute limit", got)
	}
	request["limit_minutes"] = 30
	if got := exchange(request); got.Status != "rules_conflict" || got.Rules != nil {
		t.Fatalf("stale update = %+v, want a revision conflict", got)
	}

	const writer = `C:\School\writer.exe`
	create := map[string]any{
		"action": "create_child_app_rule", "child_id": child, "expected_revision": updated.Rules.Revision,
		"app": control.AppRuleInput{ID: "writer", ExecutablePaths: []string{writer}},
	}
	created := exchange(create)
	if created.Status != "ok" || created.Rules == nil || created.Rules.Revision == "" ||
		created.Rules.Revision == updated.Rules.Revision {
		t.Fatalf("create = %+v, want rules with a new revision", created)
	}
	got = exchange(read)
	if got.Status != "ok" || got.Rules == nil || got.Rules.Revision != created.Rules.Revision ||
		len(got.Rules.Apps) != 2 || got.Rules.Apps[1].ID != "writer" ||
		len(got.Rules.Apps[1].ExecutablePaths) != 1 || got.Rules.Apps[1].ExecutablePaths[0] != writer {
		t.Fatalf("active rules = %+v, want the new revision and writer rule", got)
	}
	create["app"] = control.AppRuleInput{ID: "another", ExecutablePaths: []string{`C:\School\another.exe`}}
	if got := exchange(create); got.Status != "rules_conflict" || got.Rules != nil {
		t.Fatalf("stale create = %+v, want a revision conflict", got)
	}

	const newWriterPath = `C:\School\writer-new.exe`
	edit := map[string]any{
		"action": "edit_child_app_rule", "child_id": child, "expected_revision": created.Rules.Revision,
		"app": control.AppRuleInput{ID: "writer", ExecutablePaths: []string{newWriterPath}},
	}
	edited := exchange(edit)
	if edited.Status != "ok" || edited.Rules == nil || edited.Rules.Revision == "" ||
		edited.Rules.Revision == created.Rules.Revision {
		t.Fatalf("edit = %+v, want rules with a new revision", edited)
	}
	got = exchange(read)
	if got.Status != "ok" || got.Rules == nil || got.Rules.Revision != edited.Rules.Revision ||
		len(got.Rules.Apps) != 2 || got.Rules.Apps[1].ID != "writer" ||
		len(got.Rules.Apps[1].ExecutablePaths) != 1 || got.Rules.Apps[1].ExecutablePaths[0] != newWriterPath {
		t.Fatalf("active rules = %+v, want the new revision and edited writer path", got)
	}
	if got := exchange(edit); got.Status != "rules_conflict" || got.Rules != nil {
		t.Fatalf("stale edit = %+v, want a revision conflict", got)
	}

	remove := map[string]any{
		"action": "delete_child_app_rule", "child_id": child, "app_id": "writer",
		"expected_revision": edited.Rules.Revision,
	}
	deleted := exchange(remove)
	if deleted.Status != "ok" || deleted.Rules == nil || deleted.Rules.Revision == "" ||
		deleted.Rules.Revision == edited.Rules.Revision {
		t.Fatalf("delete = %+v, want rules with a new revision", deleted)
	}
	got = exchange(read)
	if got.Status != "ok" || got.Rules == nil || got.Rules.Revision != deleted.Rules.Revision ||
		len(got.Rules.Apps) != 1 || got.Rules.Apps[0].ID != "game" {
		t.Fatalf("active rules = %+v, want only game with the new revision", got)
	}
	if got := exchange(remove); got.Status != "rules_conflict" || got.Rules != nil {
		t.Fatalf("stale delete = %+v, want a revision conflict", got)
	}
}

func TestBrokerAppLimitUpdaterReconcilesActiveRulesWithoutRetryingWrite(t *testing.T) {
	const child = "S-1-5-21-100-200-300-1001"
	profiles := func(minutes int64) []managedapps.ChildProfile {
		return []managedapps.ChildProfile{{
			SID: child,
			Apps: []managedapps.App{{
				ID:              "game",
				ExecutablePaths: []string{`C:\Games\game.exe`},
				Policy: &policy.AppAccessPolicy{
					AppLimit: &policy.AppDailyLimit{Limit: time.Duration(minutes) * time.Minute},
				},
			}},
		}}
	}
	makeRules := func(t *testing.T, minutes int64) *control.ActiveChildRules {
		t.Helper()
		registry, err := managedapps.NewRegistry(profiles(minutes))
		if err != nil {
			t.Fatal(err)
		}
		return control.NewActiveChildRules(registry, nil)
	}

	lostReply := errors.New("broker connection closed before the update reply")
	fetchErr := errors.New("broker rule reload unavailable")
	for _, tt := range []struct {
		name        string
		sendErr     error
		fetchErr    error
		brokerLimit int64
		wantLimit   int64
	}{
		{name: "accepted", brokerLimit: 20, wantLimit: 20},
		{name: "revision conflict", sendErr: control.ErrChildRulesConflict, brokerLimit: 15, wantLimit: 15},
		{name: "lost reply after commit", sendErr: lostReply, brokerLimit: 20, wantLimit: 20},
		{name: "reload fails after commit", fetchErr: fetchErr, brokerLimit: 20, wantLimit: 10},
	} {
		t.Run(tt.name, func(t *testing.T) {
			active := makeRules(t, 10)
			before, err := active.ChildRules(child)
			if err != nil {
				t.Fatal(err)
			}
			brokerRules, err := makeRules(t, tt.brokerLimit).ChildRules(child)
			if err != nil {
				t.Fatal(err)
			}
			writes, reads := 0, 0
			writeRules := newBrokerRuleWriter(context.Background(), active,
				func(context.Context) ([]managedapps.ChildProfile, error) {
					reads++
					if tt.fetchErr != nil {
						return nil, tt.fetchErr
					}
					return profiles(tt.brokerLimit), nil
				},
			)

			result, err := writeRules(func(context.Context) (control.ChildRules, error) {
				writes++
				if tt.sendErr != nil {
					return control.ChildRules{}, tt.sendErr
				}
				return brokerRules, nil
			})
			wantErr := errors.Join(tt.sendErr, tt.fetchErr)
			if (err != nil) != (wantErr != nil) ||
				(tt.sendErr != nil && !errors.Is(err, tt.sendErr)) ||
				(tt.fetchErr != nil && !errors.Is(err, tt.fetchErr)) {
				t.Fatalf("update error = %v, want %v", err, wantErr)
			}
			if err == nil && (result.Revision != brokerRules.Revision || result.Revision == before.Revision) {
				t.Errorf("update revision = %q, want %q", result.Revision, brokerRules.Revision)
			}
			if writes != 1 || reads != 1 {
				t.Errorf("writes = %d, reads = %d, want one of each", writes, reads)
			}
			want, err := makeRules(t, tt.wantLimit).ChildRules(child)
			if err != nil {
				t.Fatal(err)
			}
			got, err := active.ChildRules(child)
			if err != nil || got.Revision != want.Revision || len(got.Apps) != 1 ||
				got.Apps[0].Policy == nil || got.Apps[0].Policy.AppLimitMinutes == nil ||
				*got.Apps[0].Policy.AppLimitMinutes != tt.wantLimit {
				t.Fatalf("active rules = %+v, error = %v, want limit %d and revision %q", got, err, tt.wantLimit, want.Revision)
			}
		})
	}
}

func TestBrokerObservationSettingsControlStartupWithoutProfilesJSON(t *testing.T) {
	const child = "S-1-5-21-100-200-300-1001"
	missing := errors.New("broker observation settings unavailable")
	for _, tt := range []struct {
		name     string
		fetchErr error
	}{
		{name: "configured without optional features"},
		{name: "settings fetch fails", fetchErr: missing},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, dbPath, pipeName, parentPipeName := parentRuntimePaths(t, "")
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			ready := false
			err := runWithParentPipe(ctx, "", dbPath, pipeName, parentPipeName, time.UTC,
				nil, func() {
					ready = true
					cancel()
				}, &launchControlOptions{
					brokerPipe: pipeName + "-broker",
					interval:   time.Hour,
					readBrokerRules: func(context.Context) ([]managedapps.ChildProfile, error) {
						return []managedapps.ChildProfile{{SID: child}}, nil
					},
					readBrokerSettings: func(context.Context) (sqlite.ObservationSettings, error) {
						return sqlite.ObservationSettings{}, tt.fetchErr
					},
				})
			if tt.fetchErr != nil {
				if ready || !errors.Is(err, tt.fetchErr) {
					t.Fatalf("ready = %t, startup error = %v, want the settings error before readiness", ready, err)
				}
			} else if !ready || !errors.Is(err, context.Canceled) {
				t.Fatalf("ready = %t, error = %v, want readiness followed by cancellation", ready, err)
			}
		})
	}
}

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
