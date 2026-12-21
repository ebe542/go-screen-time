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

func TestDeleteBrokerAppRulePersistsOnlyValidCurrentChanges(t *testing.T) {
	const child = "S-1-5-21-100-200-300-1001"
	baseline := []string{`%WINDIR%\explorer.exe`}
	profiles := []managedapps.ChildProfile{
		{SID: child, Apps: []managedapps.App{
			{ID: "writer", ExecutablePaths: []string{`C:\School\writer.exe`}},
			{ID: "game", ExecutablePaths: []string{`C:\Games\game.exe`}},
		}},
		{SID: "S-1-5-21-100-200-300-1002"},
	}
	path := filepath.Join(t.TempDir(), "rules.db")
	db, err := sqlite.OpenRuleDatabase(path)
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

	deleted, err := deleteBrokerAppRule(db, baseline, control.ChildAppRuleDelete{
		ChildID: child, AppID: "game", ExpectedRevision: before.Revision,
	})
	if err != nil || deleted.Revision == "" || deleted.Revision == before.Revision ||
		len(deleted.Apps) != 1 || deleted.Apps[0].ID != "writer" {
		t.Fatalf("delete = %+v, error = %v, want only writer and a new revision", deleted, err)
	}
	profiles[0].Apps = profiles[0].Apps[:1]
	saved, err := sqlite.ReadRuleProfiles(path)
	if err != nil || !reflect.DeepEqual(saved, profiles) {
		t.Fatalf("saved profiles = %+v, error = %v, want only game removed", saved, err)
	}
	registry, err = managedapps.NewRegistry(saved)
	if err != nil {
		t.Fatal(err)
	}
	current, err := control.NewActiveChildRules(registry, nil).ChildRules(child)
	if err != nil || !reflect.DeepEqual(current, deleted) {
		t.Fatalf("rules read from disk = %+v, error = %v, want the returned rules", current, err)
	}

	for _, tt := range []struct {
		name     string
		appID    string
		revision string
		wantErr  error
	}{
		{name: "stale revision", appID: "writer", revision: before.Revision, wantErr: control.ErrChildRulesConflict},
		{name: "unknown app ID", appID: "missing", revision: deleted.Revision},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := deleteBrokerAppRule(db, baseline, control.ChildAppRuleDelete{
				ChildID: child, AppID: tt.appID, ExpectedRevision: tt.revision,
			})
			if err == nil || (tt.wantErr != nil && !errors.Is(err, tt.wantErr)) {
				t.Fatalf("delete error = %v, want rejection (%v)", err, tt.wantErr)
			}
			got, err := db.Profiles()
			if err != nil || !reflect.DeepEqual(got, saved) {
				t.Fatalf("profiles after rejected deletion = %+v, error = %v, want the last accepted snapshot", got, err)
			}
		})
	}
}

func TestEditBrokerAppRulePersistsOnlyValidCurrentChanges(t *testing.T) {
	const child = "S-1-5-21-100-200-300-1001"
	const writer = `C:\School\writer.exe`
	const replacementPath = `C:\School\writer-new.exe`
	const game = `C:\Games\game.exe`
	baseline := []string{`%WINDIR%\explorer.exe`}
	profiles := []managedapps.ChildProfile{{
		SID:         child,
		DailyBudget: &policy.DailyBudget{WeekdayLimit: time.Hour, WeekendLimit: time.Hour},
		Apps: []managedapps.App{
			{ID: "writer", ExecutablePaths: []string{writer}},
			{ID: "game", ExecutablePaths: []string{game}},
		},
	}, {SID: "S-1-5-21-100-200-300-1002"}}
	path := filepath.Join(t.TempDir(), "rules.db")
	db, err := sqlite.OpenRuleDatabase(path)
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

	limit := int64(15)
	request := control.ChildAppRuleEdit{
		ChildID: child, ExpectedRevision: before.Revision,
		App: control.AppRuleInput{
			ID: "writer", ExecutablePaths: []string{replacementPath},
			Policy: &control.AppTimePolicyInput{
				AppLimitMinutes: &limit,
				WeekdayWindows:  []control.ChildUsageWindow{{Start: "15:00", End: "19:00"}},
			},
		},
	}
	edited, err := editBrokerAppRule(db, baseline, request)
	if err != nil || edited.Revision == "" || edited.Revision == before.Revision ||
		len(edited.Apps) != 2 || edited.Apps[0].ID != "writer" {
		t.Fatalf("edit = %+v, error = %v, want the same app ID and a new revision", edited, err)
	}
	saved, err := sqlite.ReadRuleProfiles(path)
	if err != nil || len(saved) != 2 || len(saved[0].Apps) != 2 {
		t.Fatalf("saved profiles = %+v, error = %v, want two profiles and both apps", saved, err)
	}
	app := saved[0].Apps[0]
	if app.ID != "writer" || !reflect.DeepEqual(app.ExecutablePaths, []string{replacementPath}) ||
		app.Policy == nil || app.Policy.AppLimit == nil || app.Policy.AppLimit.Limit != 15*time.Minute ||
		len(app.Policy.Schedule.WeekdayWindows) != 1 {
		t.Fatalf("stored app = %+v, want the replacement path, limit, and usage window", app)
	}
	start, end := app.Policy.Schedule.WeekdayWindows[0].ClockBounds()
	if start != "15:00" || end != "19:00" ||
		!reflect.DeepEqual(saved[0].Apps[1], profiles[0].Apps[1]) || !reflect.DeepEqual(saved[1], profiles[1]) {
		t.Fatalf("stored profiles = %+v, want the edited window and unchanged other entries", saved)
	}

	for _, tt := range []struct {
		name     string
		id       string
		path     string
		revision string
		wantErr  error
	}{
		{name: "stale revision", id: "writer", path: writer, revision: before.Revision, wantErr: control.ErrChildRulesConflict},
		{name: "unknown app ID", id: "missing", path: writer, revision: edited.Revision},
		{name: "duplicate path", id: "writer", path: `c:\games\GAME.EXE`, revision: edited.Revision},
		{name: "wildcard path", id: "writer", path: `C:\School\*.exe`, revision: edited.Revision},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rejected := request
			rejected.ExpectedRevision = tt.revision
			rejected.App.ID = tt.id
			rejected.App.ExecutablePaths = []string{tt.path}
			_, err := editBrokerAppRule(db, baseline, rejected)
			if err == nil || (tt.wantErr != nil && !errors.Is(err, tt.wantErr)) {
				t.Fatalf("edit error = %v, want rejection (%v)", err, tt.wantErr)
			}
			got, err := db.Profiles()
			if err != nil || !reflect.DeepEqual(got, saved) {
				t.Fatalf("profiles after rejected edit = %+v, error = %v, want the last accepted snapshot", got, err)
			}
		})
	}
}

func TestCreateBrokerAppRulePersistsOnlyValidCurrentChanges(t *testing.T) {
	const child = "S-1-5-21-100-200-300-1001"
	const writer = `C:\School\writer.exe`
	const game = `C:\Games\game.exe`
	baseline := []string{`%WINDIR%\explorer.exe`}
	profiles := []managedapps.ChildProfile{
		{
			SID:         child,
			DailyBudget: &policy.DailyBudget{WeekdayLimit: time.Hour, WeekendLimit: time.Hour},
			Apps:        []managedapps.App{{ID: "writer", ExecutablePaths: []string{writer}}},
		},
		{SID: "S-1-5-21-100-200-300-1002"},
	}
	path := filepath.Join(t.TempDir(), "rules.db")
	db, err := sqlite.OpenRuleDatabase(path)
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

	limit := int64(20)
	created, err := createBrokerAppRule(db, baseline, control.ChildAppRuleCreate{
		ChildID: child, ExpectedRevision: before.Revision,
		App: control.AppRuleInput{
			ID: "game", ExecutablePaths: []string{game},
			Policy: &control.AppTimePolicyInput{
				AppLimitMinutes: &limit,
				WeekdayWindows:  []control.ChildUsageWindow{{Start: "14:00", End: "19:00"}},
			},
		},
	})
	if err != nil || created.Revision == "" || created.Revision == before.Revision ||
		len(created.Apps) != 2 || created.Apps[1].ID != "game" {
		t.Fatalf("create = %+v, error = %v, want the new app and revision", created, err)
	}
	saved, err := sqlite.ReadRuleProfiles(path)
	if err != nil || len(saved) != 2 || len(saved[0].Apps) != 2 {
		t.Fatalf("persisted profiles = %+v, error = %v, want both child profiles and the new app", saved, err)
	}
	app := saved[0].Apps[1]
	if app.ID != "game" || !reflect.DeepEqual(app.ExecutablePaths, []string{game}) ||
		app.Policy == nil || app.Policy.AppLimit == nil || app.Policy.AppLimit.Limit != 20*time.Minute ||
		len(app.Policy.Schedule.WeekdayWindows) != 1 {
		t.Fatalf("stored app = %+v, want the new path, limit, and usage window", app)
	}
	start, end := app.Policy.Schedule.WeekdayWindows[0].ClockBounds()
	if start != "14:00" || end != "19:00" ||
		!reflect.DeepEqual(saved[0].Apps[0], profiles[0].Apps[0]) || !reflect.DeepEqual(saved[1], profiles[1]) {
		t.Fatalf("stored profiles = %+v, want the new usage window and unchanged existing entries", saved)
	}

	for _, tt := range []struct {
		name     string
		id       string
		path     string
		revision string
		wantErr  error
	}{
		{name: "stale revision", id: "another", path: `C:\Tools\another.exe`, revision: before.Revision, wantErr: control.ErrChildRulesConflict},
		{name: "duplicate app ID", id: "game", path: `C:\Tools\another.exe`, revision: created.Revision},
		{name: "duplicate path", id: "another", path: `c:\school\WRITER.EXE`, revision: created.Revision},
		{name: "wildcard path", id: "another", path: `C:\Tools\*.exe`, revision: created.Revision},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := createBrokerAppRule(db, baseline, control.ChildAppRuleCreate{
				ChildID: child, ExpectedRevision: tt.revision,
				App: control.AppRuleInput{ID: tt.id, ExecutablePaths: []string{tt.path}},
			})
			if err == nil || (tt.wantErr != nil && !errors.Is(err, tt.wantErr)) {
				t.Fatalf("create error = %v, want rejection (%v)", err, tt.wantErr)
			}
			got, err := db.Profiles()
			if err != nil || !reflect.DeepEqual(got, saved) {
				t.Fatalf("profiles after rejected create = %+v, error = %v, want the last accepted snapshot", got, err)
			}
		})
	}
}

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
