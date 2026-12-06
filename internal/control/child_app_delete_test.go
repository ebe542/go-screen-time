package control

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/ebe542/go-screen-time/internal/policy"
	"github.com/ebe542/go-screen-time/internal/storage/sqlite"
)

func TestDeleteChildAppRulePublishesOnlyAfterStorageSucceeds(t *testing.T) {
	const childID = activeRulesTestChild
	const addedID = "added-app"
	const addedPath = `C:\School\added.exe`
	path := filepath.Join(t.TempDir(), "usage.db")
	store, err := sqlite.Open(path, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	active := NewActiveChildRules(activeRulesTestRegistry(t), store.SaveAppLimitOverride)
	before, err := active.ChildRules(childID)
	if err != nil {
		t.Fatal(err)
	}
	created, err := active.CreateChildAppRule(ChildAppRuleCreate{
		ChildID: childID, ExpectedRevision: before.Revision,
		App: AppRuleInput{ID: addedID, ExecutablePaths: []string{addedPath}},
	}, store.InsertAppRule)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveAppLimitOverride(childID, addedID, 0); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, time.December, 6, 12, 0, 0, 0, time.UTC)
	if err := store.RecordAppUsageWithGrants(childID, addedID, at, at.Add(time.Minute), policy.AppAccessPolicy{}); err != nil {
		t.Fatal(err)
	}

	deletes := 0
	deleteFailure := errors.New("database delete failed")
	failDelete := func(string, string) error {
		deletes++
		return deleteFailure
	}
	request := ChildAppRuleDelete{ChildID: childID, AppID: addedID, ExpectedRevision: before.Revision}
	if _, err := active.DeleteChildAppRule(request, failDelete); !errors.Is(err, ErrChildRulesConflict) || deletes != 0 {
		t.Fatalf("stale delete = %v, storage calls = %d, want conflict and no delete", err, deletes)
	}
	request.ExpectedRevision = created.Revision
	baseDelete := request
	baseDelete.AppID = "game"
	if _, err := active.DeleteChildAppRule(baseDelete, failDelete); err == nil || deletes != 0 {
		t.Fatalf("base app delete = %v, storage calls = %d, want error and no delete", err, deletes)
	}
	if _, err := active.DeleteChildAppRule(request, failDelete); !errors.Is(err, deleteFailure) || deletes != 1 {
		t.Fatalf("failed delete = %v, storage calls = %d, want database error and one attempt", err, deletes)
	}
	if got, err := active.ChildRules(childID); err != nil || got.Revision != created.Revision || len(got.Apps) != 2 {
		t.Fatalf("rules after failed delete = %+v, %v, want the unchanged profile", got, err)
	}

	removed, err := active.DeleteChildAppRule(request, store.DeleteAppRule)
	if err != nil || removed.Revision != before.Revision || len(removed.Apps) != 1 || removed.Apps[0].ID != "game" {
		t.Fatalf("rules after delete = %+v, %v, want only the base app", removed, err)
	}
	if _, found := active.Registry().Match(childID, addedPath); found {
		t.Error("deleted app is still present in the active registry")
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := sqlite.Open(path, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	if got, err := reopened.AppRules(); err != nil || len(got) != 0 {
		t.Errorf("stored rules after reopen = %+v, %v, want none", got, err)
	}
	if got, err := reopened.AppLimitOverrides(); err != nil || len(got) != 0 {
		t.Errorf("stored overrides after reopen = %+v, %v, want none", got, err)
	}
	if got, err := reopened.DailyUsage(childID, at); err != nil || got.Actual != time.Minute || len(got.Apps) != 1 || got.Apps[0].AppID != addedID {
		t.Errorf("usage after reopen = %+v, %v, want the deleted app's recorded minute", got, err)
	}
}
