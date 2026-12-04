package control

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/ebe542/go-screen-time/internal/managedapps"
	"github.com/ebe542/go-screen-time/internal/policy"
)

func TestParentSessionChildRulesReturnsEffectiveRules(t *testing.T) {
	const parentSID = "S-1-5-21-100-200-300-1001"
	const childSID = "S-1-5-21-100-200-300-1002"
	const password = "test parent password"
	start, err := policy.NewTimeOfDay(14, 30)
	if err != nil {
		t.Fatal(err)
	}
	end, err := policy.NewTimeOfDay(24, 0)
	if err != nil {
		t.Fatal(err)
	}
	window, err := policy.NewUsageWindow(start, end)
	if err != nil {
		t.Fatal(err)
	}
	registry, err := managedapps.NewRegistry([]managedapps.ChildProfile{{
		SID:       childSID,
		BreakRule: policy.BreakRule{After: 45 * time.Minute, Duration: 10 * time.Minute},
		Apps: []managedapps.App{
			{ID: "writer", ExecutablePaths: []string{`C:\School\writer.exe`}},
			{ID: "game", ExecutablePaths: []string{`C:\Games\game.exe`}, Policy: &policy.AppAccessPolicy{
				SharedBudget: policy.DailyBudget{WeekdayLimit: 2 * time.Hour, WeekendLimit: 3 * time.Hour},
				Schedule:     policy.UsageSchedule{WeekdayWindows: []policy.UsageWindow{window}},
				AppLimit:     &policy.AppDailyLimit{Limit: 0},
			}},
		},
	}})
	if err != nil {
		t.Fatalf("create registry: %v", err)
	}
	login := NewParentLogin(NewParentAuthenticator([]string{parentSID}, func(candidate string) bool {
		return candidate == password
	}))
	reads := 0
	reports := NewParentUsageReports(time.UTC, nil, nil).WithChildProfiles(func(sid string) (managedapps.ChildProfile, bool) {
		reads++
		return registry.Profile(sid)
	})
	session := NewParentSessionWithReports(parentSID, login, reports)
	if _, err := session.ChildRules(childSID); !errors.Is(err, ErrParentLoginRequired) || reads != 0 {
		t.Fatalf("unauthenticated rules error = %v, profile reads = %d", err, reads)
	}
	if !session.Login(password, time.Unix(100, 0).UTC()) {
		t.Fatal("parent could not log in")
	}
	if _, err := session.ChildRules("unknown"); !errors.Is(err, ErrChildRulesNotFound) {
		t.Errorf("unknown child error = %v, want child rules not found", err)
	}
	rules, err := session.ChildRules(childSID)
	if err != nil {
		t.Fatalf("read child rules: %v", err)
	}
	if rules.Revision == "" {
		t.Fatal("child rules have no revision")
	}
	again, err := session.ChildRules(childSID)
	if err != nil || again.Revision != rules.Revision {
		t.Fatalf("unchanged rules revision = %q, error = %v, want %q", again.Revision, err, rules.Revision)
	}
	encoded, err := json.Marshal(rules)
	if err != nil {
		t.Fatalf("encode child rules: %v", err)
	}
	const wantJSON = `{
		"child_id": "S-1-5-21-100-200-300-1002",
		"break": {"after_minutes": 45, "duration_minutes": 10},
		"apps": [
			{"id": "writer", "executable_paths": ["C:\\School\\writer.exe"]},
			{"id": "game", "executable_paths": ["C:\\Games\\game.exe"], "policy": {
				"shared_budget": {"weekday_minutes": 120, "weekend_minutes": 180},
				"weekday_windows": [{"start": "14:30", "end": "24:00"}],
				"weekend_windows": [],
				"app_limit_minutes": 0
			}}
		]
	}`
	var got, want map[string]any
	if err := json.Unmarshal(encoded, &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(wantJSON), &want); err != nil {
		t.Fatal(err)
	}
	want["revision"] = rules.Revision
	if !reflect.DeepEqual(got, want) {
		t.Errorf("child rules = %s, want %s", encoded, wantJSON)
	}

	profile, found := registry.Profile(childSID)
	if !found {
		t.Fatal("missing child profile")
	}
	profile.Apps[1].Policy.AppLimit.Limit = time.Minute
	registry, err = managedapps.NewRegistry([]managedapps.ChildProfile{profile})
	if err != nil {
		t.Fatalf("replace registry for test: %v", err)
	}
	updated, err := session.ChildRules(childSID)
	if err != nil || updated.Revision == "" || updated.Revision == rules.Revision {
		t.Fatalf("changed rules revision = %q, error = %v, want a new revision", updated.Revision, err)
	}
}
