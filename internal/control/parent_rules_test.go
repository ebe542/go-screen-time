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

func TestValidateAppLimitUpdate(t *testing.T) {
	const childID = "S-1-5-21-100-200-300-1002"
	const revision = "current-revision"
	current := ChildRules{ChildID: childID, Revision: revision, Apps: []ChildAppRule{
		{ID: "game", Policy: &ChildAppPolicy{}},
		{ID: "writer"},
	}}
	for _, tt := range []struct {
		name         string
		childID      string
		appID        string
		revision     string
		minutes      int64
		want         time.Duration
		wantError    bool
		wantConflict bool
	}{
		{name: "positive limit", childID: childID, appID: "game", revision: revision, minutes: 25, want: 25 * time.Minute},
		{name: "zero limit", childID: childID, appID: "game", revision: revision},
		{name: "negative limit", childID: childID, appID: "game", revision: revision, minutes: -1, wantError: true},
		{name: "duration overflow", childID: childID, appID: "game", revision: revision, minutes: (1<<63-1)/int64(time.Minute) + 1, wantError: true},
		{name: "unknown app", childID: childID, appID: "unknown", revision: revision, wantError: true},
		{name: "unrestricted app", childID: childID, appID: "writer", revision: revision, wantError: true},
		{name: "missing app ID", childID: childID, revision: revision, wantError: true},
		{name: "other child", childID: "other", appID: "game", revision: revision, wantError: true},
		{name: "missing revision", childID: childID, appID: "game", wantError: true},
		{name: "stale revision", childID: childID, appID: "game", revision: "previous-revision", wantError: true, wantConflict: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ValidateAppLimitUpdate(current, AppLimitUpdate{
				ChildID: tt.childID, AppID: tt.appID,
				LimitMinutes: tt.minutes, ExpectedRevision: tt.revision,
			})
			if got != tt.want || (err != nil) != tt.wantError || errors.Is(err, ErrChildRulesConflict) != tt.wantConflict {
				t.Errorf("limit = %s, error = %v, want %s, error = %t and conflict = %t",
					got, err, tt.want, tt.wantError, tt.wantConflict)
			}
		})
	}
}

func TestChildRulesIncludeWebsitesInReportAndRevision(t *testing.T) {
	read := func(limit time.Duration) ChildRules {
		t.Helper()
		registry, err := managedapps.NewRegistry([]managedapps.ChildProfile{{
			SID: activeRulesTestChild,
			Apps: []managedapps.App{{
				ID: "firefox", ExecutablePaths: []string{`C:\Firefox\firefox.exe`},
				Websites: []managedapps.Website{
					{ID: "school", Hostname: "schule.example"},
					{ID: "media", Hostname: "video.example", Policy: &policy.AppAccessPolicy{
						SharedBudget: policy.DailyBudget{WeekdayLimit: time.Hour, WeekendLimit: 2 * time.Hour},
						AppLimit:     &policy.AppDailyLimit{Limit: limit},
					}},
				},
			}},
		}})
		if err != nil {
			t.Fatal(err)
		}
		rules, err := readChildRules(registry.Profile, activeRulesTestChild)
		if err != nil {
			t.Fatal(err)
		}
		return rules
	}

	rules := read(30 * time.Minute)
	data, err := json.Marshal(rules)
	if err != nil {
		t.Fatal(err)
	}
	var report struct {
		Apps []struct {
			Websites []struct {
				ID       string          `json:"id"`
				Hostname string          `json:"hostname"`
				Policy   *ChildAppPolicy `json:"policy"`
			} `json:"websites"`
		} `json:"apps"`
	}
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	if len(report.Apps) != 1 || len(report.Apps[0].Websites) != 2 {
		t.Fatalf("rules = %s, want two websites under Firefox", data)
	}
	school, media := report.Apps[0].Websites[0], report.Apps[0].Websites[1]
	if school.ID != "school" || school.Hostname != "schule.example" || school.Policy != nil ||
		media.ID != "media" || media.Hostname != "video.example" || media.Policy == nil ||
		media.Policy.AppLimitMinutes == nil || *media.Policy.AppLimitMinutes != 30 ||
		media.Policy.SharedBudget != (ChildSharedBudget{WeekdayMinutes: 60, WeekendMinutes: 120}) {
		t.Errorf("rules = %s, want unrestricted school and timed media rules", data)
	}
	if rules.Revision == "" || read(30*time.Minute).Revision != rules.Revision ||
		read(15*time.Minute).Revision == rules.Revision {
		t.Error("revision must be stable for identical rules and change with the website limit")
	}
}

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
