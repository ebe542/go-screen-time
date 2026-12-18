package sqlite

import (
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/ebe542/go-screen-time/internal/managedapps"
	"github.com/ebe542/go-screen-time/internal/policy"
)

func TestRuleDatabaseReplacesProfilesOnlyFromCurrentSnapshot(t *testing.T) {
	const child = "S-1-5-21-100-200-300-1001"
	profilesWithLimit := func(limit time.Duration) []managedapps.ChildProfile {
		return []managedapps.ChildProfile{
			{SID: child, Apps: []managedapps.App{{
				ID:              "game",
				ExecutablePaths: []string{`C:\Games\game.exe`},
				Policy:          &policy.AppAccessPolicy{AppLimit: &policy.AppDailyLimit{Limit: limit}},
			}}},
			{SID: "S-1-5-21-100-200-300-1002"},
		}
	}
	path := filepath.Join(t.TempDir(), "rules.db")
	open := func() *RuleDatabase {
		t.Helper()
		db, err := OpenRuleDatabase(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		return db
	}
	db := open()
	if err := db.ImportProfiles(profilesWithLimit(10 * time.Minute)); err != nil {
		t.Fatal(err)
	}
	other := open()
	first, err := db.Profiles()
	if err != nil {
		t.Fatal(err)
	}
	stale, err := other.Profiles()
	if err != nil {
		t.Fatal(err)
	}

	want := profilesWithLimit(20 * time.Minute)
	if err := db.ReplaceProfiles(first, want); err != nil {
		t.Fatalf("replace current profiles: %v", err)
	}
	if err := other.ReplaceProfiles(stale, profilesWithLimit(30*time.Minute)); !errors.Is(err, ErrRuleSnapshotConflict) {
		t.Fatalf("replace stale profiles: %v, want snapshot conflict", err)
	}

	invalid := []managedapps.ChildProfile{want[0], want[0]}
	if err := db.ReplaceProfiles(want, invalid); err == nil {
		t.Fatal("replacement accepted duplicate child SIDs")
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := other.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := open().Profiles()
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("profiles after reopen = %#v, error = %v, want %#v", got, err, want)
	}
}

func TestRuleDatabaseImportsProfilesOnceAndPreservesThemOnReopen(t *testing.T) {
	window := func(startHour, startMinute, endHour, endMinute int) policy.UsageWindow {
		t.Helper()
		start, err := policy.NewTimeOfDay(startHour, startMinute)
		if err != nil {
			t.Fatal(err)
		}
		end, err := policy.NewTimeOfDay(endHour, endMinute)
		if err != nil {
			t.Fatal(err)
		}
		value, err := policy.NewUsageWindow(start, end)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	budget := policy.DailyBudget{WeekdayLimit: 2 * time.Hour, WeekendLimit: 3 * time.Hour}
	breakRule := policy.BreakRule{After: 45 * time.Minute, Duration: 10 * time.Minute}
	profiles := []managedapps.ChildProfile{
		{
			SID: "S-1-5-21-100-200-300-1001", DailyBudget: &budget, BreakRule: breakRule,
			Apps: []managedapps.App{
				{
					ID: "game", ExecutablePaths: []string{`C:\Games\game.exe`, `C:\Games\launcher.exe`},
					Policy: &policy.AppAccessPolicy{
						Schedule: policy.UsageSchedule{
							WeekdayWindows: []policy.UsageWindow{window(14, 30, 19, 0)},
							WeekendWindows: []policy.UsageWindow{window(10, 0, 24, 0)},
						},
						SharedBudget: budget,
						AppLimit:     &policy.AppDailyLimit{Limit: 0},
						BreakRule:    breakRule,
					},
				},
				{ID: "writer", ExecutablePaths: []string{`C:\School\writer.exe`}},
			},
		},
		{SID: "S-1-5-21-100-200-300-1002"},
	}

	path := filepath.Join(t.TempDir(), "rules.db")
	db, err := OpenRuleDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	invalid := []managedapps.ChildProfile{profiles[0], profiles[0]}
	if err := db.ImportProfiles(invalid); err == nil {
		t.Fatal("import accepted duplicate child SIDs")
	}
	if got, err := db.Profiles(); err != nil || len(got) != 0 {
		t.Fatalf("profiles after failed import = %+v, error = %v, want an empty database", got, err)
	}
	if err := db.ImportProfiles(profiles); err != nil {
		t.Fatalf("import effective profiles: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := OpenRuleDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	var migrations int
	if err := reopened.db.QueryRow("SELECT COUNT(*) FROM schema_migrations WHERE version = 1").Scan(&migrations); err != nil || migrations != 1 {
		t.Errorf("rule schema migration count = %d, error = %v, want one recorded migration", migrations, err)
	}
	var usageTables int
	if err := reopened.db.QueryRow("SELECT COUNT(*) FROM sqlite_schema WHERE type = 'table' AND name = 'daily_usage'").Scan(&usageTables); err != nil || usageTables != 0 {
		t.Errorf("usage tables in rule database = %d, error = %v, want none", usageTables, err)
	}
	replacement := []managedapps.ChildProfile{{SID: profiles[0].SID}}
	if err := reopened.ImportProfiles(replacement); err == nil {
		t.Fatal("second import overwrote the initialized database")
	}
	got, err := reopened.Profiles()
	if err != nil || !reflect.DeepEqual(got, profiles) {
		t.Fatalf("profiles after reopen and rejected import = %#v, error = %v, want %#v", got, err, profiles)
	}
}
