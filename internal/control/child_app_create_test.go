package control

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/ebe542/go-screen-time/internal/managedapps"
	"github.com/ebe542/go-screen-time/internal/policy"
)

func TestActiveChildRulesPublishesOnlySavedNewApps(t *testing.T) {
	const childID = activeRulesTestChild
	const appID = "new-game"
	const executable = `C:\Games\new.exe`
	budget := policy.DailyBudget{WeekdayLimit: 30 * time.Minute, WeekendLimit: time.Hour}
	profile, _ := activeRulesTestRegistry(t).Profile(childID)
	profile.DailyBudget = &budget
	base, err := managedapps.NewRegistry([]managedapps.ChildProfile{profile})
	if err != nil {
		t.Fatal(err)
	}
	active, err := NewActiveChildRulesWithOverrides(base, []policy.AppLimitOverride{
		{ChildID: childID, AppID: "game", Limit: 12 * time.Minute},
	}, func(string, string, time.Duration) error { return nil }, func(string, string) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	before, err := active.ChildRules(childID)
	if err != nil {
		t.Fatal(err)
	}
	minutes := int64(8)
	request := ChildAppRuleCreate{
		ChildID: childID, ExpectedRevision: before.Revision,
		App: AppRuleInput{ID: appID, ExecutablePaths: []string{executable}, Policy: &AppTimePolicyInput{
			WeekdayWindows: []ChildUsageWindow{{Start: "14:00", End: "24:00"}}, AppLimitMinutes: &minutes,
		}},
	}
	writeFailure := errors.New("app rule insert failed")
	writeErr := writeFailure
	writes := 0
	insert := func(entry policy.StoredAppRule) error {
		writes++
		var input AppRuleInput
		if err := json.Unmarshal([]byte(entry.Definition), &input); err != nil || entry.ChildID != childID ||
			entry.AppID != appID || input.ID != appID || input.Policy == nil || input.Policy.AppLimitMinutes == nil ||
			*input.Policy.AppLimitMinutes != minutes {
			t.Errorf("stored rule = %+v, decoded = %+v, error = %v", entry, input, err)
		}
		return writeErr
	}
	if _, err := active.CreateChildAppRule(request, insert); !errors.Is(err, writeFailure) {
		t.Fatalf("failed create error = %v, want %v", err, writeFailure)
	}
	if got, err := active.ChildRules(childID); err != nil || got.Revision != before.Revision || len(got.Apps) != 1 {
		t.Fatalf("rules after failed insert = %+v, %v, want the original rules", got, err)
	}
	writeErr = nil
	created, err := active.CreateChildAppRule(request, insert)
	if err != nil || created.Revision == "" || created.Revision == before.Revision || len(created.Apps) != 2 {
		t.Fatalf("created rules = %+v, %v, want the new app and revision", created, err)
	}
	if assignment, ok := active.Registry().Match(childID, executable); !ok || assignment.AppID != appID ||
		assignment.Policy == nil || assignment.Policy.AppLimit == nil || assignment.Policy.AppLimit.Limit != 8*time.Minute {
		t.Errorf("active assignment = %+v, want the new app with its eight-minute limit", assignment)
	}
	if _, err := active.CreateChildAppRule(request, insert); !errors.Is(err, ErrChildRulesConflict) || writes != 2 {
		t.Errorf("stale create error = %v, inserts = %d, want conflict and only two prior inserts", err, writes)
	}

	updated, err := active.UpdateAppLimit(AppLimitUpdate{
		ChildID: childID, AppID: appID, ExpectedRevision: created.Revision, LimitMinutes: 5,
	})
	if err != nil {
		t.Fatalf("update new app limit: %v", err)
	}
	reset, err := active.ResetAppLimit(AppLimitReset{ChildID: childID, AppID: appID, ExpectedRevision: updated.Revision})
	if err != nil || reset.Revision != created.Revision {
		t.Errorf("reset new app = %+v, %v, want the original limit and the other app's override", reset, err)
	}
}

func TestPrepareChildAppRule(t *testing.T) {
	const childID = "S-1-5-21-100-200-300-1200"
	const writerPath = `C:\School\writer.exe`
	const gamePath = `C:\Games\game.exe`
	budget := policy.DailyBudget{WeekdayLimit: 30 * time.Minute, WeekendLimit: time.Hour}
	base, err := managedapps.NewRegistry([]managedapps.ChildProfile{{
		SID: childID, DailyBudget: &budget,
		Apps: []managedapps.App{{ID: "writer", ExecutablePaths: []string{writerPath}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	current, err := readChildRules(base.Profile, childID)
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name      string
		appID     string
		path      string
		policy    *AppTimePolicyInput
		stale     bool
		wantError bool
	}{
		{name: "unrestricted", appID: "game", path: gamePath},
		{name: "timed with shared budget", appID: "game", path: gamePath, policy: &AppTimePolicyInput{
			WeekdayWindows: []ChildUsageWindow{{Start: "14:00", End: "24:00"}},
		}},
		{name: "duplicate ID", appID: "writer", path: gamePath, wantError: true},
		{name: "duplicate path", appID: "game", path: `c:\SCHOOL\writer.exe`, wantError: true},
		{name: "invalid window", appID: "game", path: gamePath, policy: &AppTimePolicyInput{
			WeekdayWindows: []ChildUsageWindow{{Start: "20:00", End: "14:00"}},
		}, wantError: true},
		{name: "stale revision", appID: "game", path: gamePath, stale: true, wantError: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			revision := current.Revision
			if tt.stale {
				revision = "old-revision"
			}
			got, err := PrepareChildAppRule(base, ChildAppRuleCreate{
				ChildID: childID, ExpectedRevision: revision,
				App: AppRuleInput{ID: tt.appID, ExecutablePaths: []string{tt.path}, Policy: tt.policy},
			})
			if (err != nil) != tt.wantError || errors.Is(err, ErrChildRulesConflict) != tt.stale {
				t.Fatalf("prepare rule error = %v, want error = %t and conflict = %t", err, tt.wantError, tt.stale)
			}
			if tt.wantError {
				return
			}
			if got.SID != childID || len(got.Apps) != 2 || got.Apps[0].ID != "writer" {
				t.Fatalf("prepared profile = %+v, want the existing and new apps", got)
			}
			app := got.Apps[1]
			if app.ID != tt.appID || len(app.ExecutablePaths) != 1 || app.ExecutablePaths[0] != tt.path {
				t.Errorf("new app = %+v, want %q at %q", app, tt.appID, tt.path)
			}
			if tt.policy == nil {
				if app.Policy != nil {
					t.Error("new unrestricted app has a time policy")
				}
			} else if app.Policy == nil || app.Policy.SharedBudget != budget || app.Policy.AppLimit != nil || len(app.Policy.Schedule.WeekdayWindows) != 1 {
				t.Errorf("new time policy = %+v, want the shared child budget and one weekday window", app.Policy)
			}
			if original, _ := base.Profile(childID); len(original.Apps) != 1 {
				t.Error("preparing a rule modified the active registry")
			}
		})
	}
}
