package control

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/ebe542/go-screen-time/internal/managedapps"
	"github.com/ebe542/go-screen-time/internal/policy"
)

func TestEditChildAppRuleReplacesSettingsAndClearsOverride(t *testing.T) {
	const childID = activeRulesTestChild
	const appID = "added"
	const originalPath = `C:\School\old.exe`
	const editedPath = `C:\School\new.exe`
	profile, _ := activeRulesTestRegistry(t).Profile(childID)
	profile.DailyBudget = &policy.DailyBudget{WeekdayLimit: time.Hour}
	base, err := managedapps.NewRegistry([]managedapps.ChildProfile{profile})
	if err != nil {
		t.Fatal(err)
	}
	store := openControllerStore(t, filepath.Join(t.TempDir(), "usage.db"))
	t.Cleanup(func() { _ = store.Close() })
	active := NewActiveChildRules(base, store.SaveAppLimitOverride)
	rules, err := active.ChildRules(childID)
	if err != nil {
		t.Fatal(err)
	}
	created, err := active.CreateChildAppRule(ChildAppRuleCreate{
		ChildID: childID, ExpectedRevision: rules.Revision,
		App: AppRuleInput{ID: appID, ExecutablePaths: []string{originalPath}, Policy: &AppTimePolicyInput{}},
	}, store.InsertAppRule)
	if err != nil {
		t.Fatal(err)
	}
	overridden, err := active.UpdateAppLimit(AppLimitUpdate{
		ChildID: childID, AppID: appID, ExpectedRevision: created.Revision, LimitMinutes: 5,
	})
	if err != nil {
		t.Fatal(err)
	}
	limit := int64(20)
	request := ChildAppRuleEdit{
		ChildID: childID, ExpectedRevision: overridden.Revision,
		App: AppRuleInput{ID: appID, ExecutablePaths: []string{editedPath}, Policy: &AppTimePolicyInput{
			WeekdayWindows: []ChildUsageWindow{{Start: "15:00", End: "19:00"}}, AppLimitMinutes: &limit,
		}},
	}
	writes := 0
	writeFailure := errors.New("app rule update failed")
	failSave := func(policy.StoredAppRule) error {
		writes++
		return writeFailure
	}
	stale := request
	stale.ExpectedRevision = created.Revision
	if _, err := active.EditChildAppRule(stale, failSave); !errors.Is(err, ErrChildRulesConflict) || writes != 0 {
		t.Fatalf("stale edit = %v, writes = %d, want conflict and no writes", err, writes)
	}
	duplicate := request
	duplicate.App.ExecutablePaths = []string{activeRulesTestPath}
	if _, err := active.EditChildAppRule(duplicate, failSave); err == nil || writes != 0 {
		t.Fatalf("duplicate path edit = %v, writes = %d, want error and no writes", err, writes)
	}
	if _, err := active.EditChildAppRule(request, failSave); !errors.Is(err, writeFailure) || writes != 1 {
		t.Fatalf("failed edit = %v, writes = %d, want storage error", err, writes)
	}
	if got, err := active.ChildRules(childID); err != nil || got.Revision != overridden.Revision {
		t.Fatalf("rules after failed edit = %+v, %v, want the original revision", got, err)
	}

	edited, err := active.EditChildAppRule(request, store.UpdateAppRule)
	if err != nil || edited.Revision == overridden.Revision || len(edited.Apps) != 2 {
		t.Fatalf("edited rules = %+v, %v, want a new revision and both apps", edited, err)
	}
	app := edited.Apps[1]
	if app.ID != appID || app.Policy == nil || app.Policy.AppLimitMinutes == nil || *app.Policy.AppLimitMinutes != limit ||
		len(app.Policy.WeekdayWindows) != 1 || app.Policy.WeekdayWindows[0].Start != "15:00" {
		t.Errorf("edited app = %+v, want the new time policy", app)
	}
	if _, found := active.Registry().Match(childID, originalPath); found {
		t.Error("the old executable path is still active")
	}
	if assignment, found := active.Registry().Match(childID, editedPath); !found || assignment.AppID != appID {
		t.Errorf("new executable assignment = %+v, found = %t", assignment, found)
	}
	if overrides, err := store.AppLimitOverrides(); err != nil || len(overrides) != 0 {
		t.Errorf("saved overrides after edit = %+v, %v, want none", overrides, err)
	}
	request.ExpectedRevision = edited.Revision
	request.App.Policy = nil
	if unrestricted, err := active.EditChildAppRule(request, store.UpdateAppRule); err != nil ||
		len(unrestricted.Apps) != 2 || unrestricted.Apps[1].Policy != nil {
		t.Errorf("unrestricted edit = %+v, %v, want a rule without a time policy", unrestricted, err)
	}
}
