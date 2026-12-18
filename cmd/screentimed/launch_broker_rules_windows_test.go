package main

import (
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/ebe542/go-screen-time/internal/control"
	"github.com/ebe542/go-screen-time/internal/managedapps"
	"github.com/ebe542/go-screen-time/internal/policy"
	"github.com/ebe542/go-screen-time/internal/storage/sqlite"
)

func TestUpdateBrokerAppLimitPersistsOnlyValidCurrentChanges(t *testing.T) {
	const child = "S-1-5-21-100-200-300-1001"
	profiles := []managedapps.ChildProfile{
		{SID: child, Apps: []managedapps.App{
			{ID: "game", ExecutablePaths: []string{`C:\Games\game.exe`},
				Policy: &policy.AppAccessPolicy{AppLimit: &policy.AppDailyLimit{Limit: 10 * time.Minute}}},
			{ID: "writer", ExecutablePaths: []string{`C:\School\writer.exe`}},
		}},
		{SID: "S-1-5-21-100-200-300-1002"},
	}
	db, err := sqlite.OpenRuleDatabase(filepath.Join(t.TempDir(), "rules.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.ImportProfiles(profiles); err != nil {
		t.Fatal(err)
	}
	registry, err := managedapps.NewRegistry(profiles)
	if err != nil {
		t.Fatal(err)
	}
	before, err := control.NewActiveChildRules(registry, nil).ChildRules(child)
	if err != nil {
		t.Fatal(err)
	}
	request := control.AppLimitUpdate{
		ChildID: child, AppID: "game", LimitMinutes: 20, ExpectedRevision: before.Revision,
	}
	updated, err := updateBrokerAppLimit(db, request)
	if err != nil {
		t.Fatalf("update current limit: %v", err)
	}
	saved, err := db.Profiles()
	if err != nil {
		t.Fatal(err)
	}
	profiles[0].Apps[0].Policy.AppLimit.Limit = 20 * time.Minute
	if !reflect.DeepEqual(saved, profiles) {
		t.Fatalf("stored profiles = %#v, want only the game limit changed", saved)
	}
	registry, err = managedapps.NewRegistry(saved)
	if err != nil {
		t.Fatal(err)
	}
	want, err := control.NewActiveChildRules(registry, nil).ChildRules(child)
	if err != nil || updated.Revision == "" || updated.Revision == before.Revision || !reflect.DeepEqual(updated, want) {
		t.Fatalf("updated rules = %+v, want persisted rules %+v with a new revision, error = %v", updated, want, err)
	}

	request.LimitMinutes = 30
	if _, err := updateBrokerAppLimit(db, request); !errors.Is(err, control.ErrChildRulesConflict) {
		t.Fatalf("stale update error = %v, want a revision conflict", err)
	}
	request.AppID, request.ExpectedRevision = "writer", updated.Revision
	if _, err := updateBrokerAppLimit(db, request); err == nil {
		t.Fatal("update accepted a limit for an unrestricted app")
	}
	after, err := db.Profiles()
	if err != nil || !reflect.DeepEqual(after, saved) {
		t.Fatalf("profiles after rejected updates = %#v, error = %v, want the last accepted snapshot", after, err)
	}
}
