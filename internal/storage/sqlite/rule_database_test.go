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

func TestRuleDatabaseInitializesProfilesAndServiceSettingsTogether(t *testing.T) {
	profiles := []managedapps.ChildProfile{{SID: "S-1-5-21-100-200-300-1001"}}
	settings := BrokerSettings{
		ExeEnforcementMode: "AuditOnly",
		Baseline:           []string{`%WINDIR%\explorer.exe`},
	}
	observation := ObservationSettings{Parents: &ParentSettings{
		AllowedSIDs: []string{"S-1-5-21-100-200-300-1002"}, PasswordVerifier: "test-verifier",
	}}

	for _, tt := range []struct {
		name        string
		profiles    []managedapps.ChildProfile
		rejectTable string
	}{
		{name: "invalid profiles", profiles: []managedapps.ChildProfile{profiles[0], profiles[0]}},
		{name: "broker settings write fails", profiles: profiles, rejectTable: "broker_settings"},
		{name: "observation settings write fails", profiles: profiles, rejectTable: "observation_settings"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			db, err := OpenRuleDatabase(filepath.Join(t.TempDir(), "rules.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if tt.rejectTable != "" {
				if _, err := db.db.Exec(`
					CREATE TRIGGER reject_service_settings
					BEFORE INSERT ON ` + tt.rejectTable + `
					BEGIN
						SELECT RAISE(ABORT, 'simulated service settings write failure');
					END
				`); err != nil {
					t.Fatal(err)
				}
			}
			if err := db.Initialize(tt.profiles, settings, observation); err == nil {
				t.Fatal("initialization succeeded despite invalid input or a rejected write")
			}
			if got, err := db.Profiles(); err != nil || len(got) != 0 {
				t.Fatalf("profiles after failed initialization = %+v, error = %v, want no profiles", got, err)
			}
			if _, err := db.BrokerSettings(); err == nil {
				t.Fatal("failed initialization left broker settings behind")
			}
			if _, err := db.ObservationSettings(); err == nil {
				t.Fatal("failed initialization left observation settings behind")
			}
		})
	}

	db, err := OpenRuleDatabase(filepath.Join(t.TempDir(), "rules.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Initialize(profiles, settings, observation); err != nil {
		t.Fatalf("initialize rules database: %v", err)
	}
	replacement := []managedapps.ChildProfile{{SID: "S-1-5-21-100-200-300-1002"}}
	otherSettings := BrokerSettings{ExeEnforcementMode: "Enabled", Baseline: []string{`%WINDIR%\System32\dwm.exe`}}
	if err := db.Initialize(replacement, otherSettings, ObservationSettings{}); err == nil {
		t.Fatal("second initialization overwrote an installed rules database")
	}
	if got, err := db.Profiles(); err != nil || !reflect.DeepEqual(got, profiles) {
		t.Fatalf("profiles after initialization = %+v, error = %v, want %+v", got, err, profiles)
	}
	if got, err := db.BrokerSettings(); err != nil || !reflect.DeepEqual(got, settings) {
		t.Fatalf("broker settings after initialization = %+v, error = %v, want %+v", got, err, settings)
	}
	if got, err := db.ObservationSettings(); err != nil || !reflect.DeepEqual(got, observation) {
		t.Fatalf("observation settings after initialization = %+v, error = %v, want %+v", got, err, observation)
	}
}

func TestRuleDatabasePersistsObservationSettings(t *testing.T) {
	for _, tt := range []struct {
		name     string
		settings ObservationSettings
	}{
		{name: "parent access and offline bonus", settings: ObservationSettings{
			Parents: &ParentSettings{
				AllowedSIDs:      []string{"S-1-5-21-100-200-300-1002", "S-1-5-21-100-200-300-1003"},
				PasswordVerifier: "test-password-verifier",
			},
			Bonus: &BonusSettings{
				PCID:                  "test-pc",
				PCPrivateKeyFile:      `C:\ProgramData\GoScreenTime\keys\pc.key`,
				TrustedParentKeyFiles: []string{`C:\ProgramData\GoScreenTime\keys\parent.pub`},
			},
		}},
		{name: "configured without optional features"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "rules.db")
			db, err := OpenRuleDatabase(path)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = db.Close() })
			if _, err := db.ObservationSettings(); err == nil {
				t.Fatal("reading missing observation settings succeeded")
			}

			profiles := []managedapps.ChildProfile{{SID: "S-1-5-21-100-200-300-1001"}}
			broker := BrokerSettings{ExeEnforcementMode: "AuditOnly", Baseline: []string{`%WINDIR%\explorer.exe`}}
			if err := db.Initialize(profiles, broker, ObservationSettings{}); err != nil {
				t.Fatal(err)
			}
			if err := db.SaveObservationSettings(tt.settings); err != nil {
				t.Fatalf("save observation settings: %v", err)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}

			reopened, err := OpenRuleDatabase(path)
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()
			got, err := reopened.ObservationSettings()
			if err != nil || !reflect.DeepEqual(got, tt.settings) {
				t.Fatalf("observation settings after reopen = %+v, error = %v, want %+v", got, err, tt.settings)
			}
			if got, err := reopened.BrokerSettings(); err != nil || !reflect.DeepEqual(got, broker) {
				t.Fatalf("broker settings after save = %+v, error = %v, want the unchanged settings", got, err)
			}
			if got, err := reopened.Profiles(); err != nil || !reflect.DeepEqual(got, profiles) {
				t.Fatalf("profiles after save = %+v, error = %v, want the unchanged profiles", got, err)
			}
		})
	}
}

func TestRuleDatabasePersistsBrokerSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rules.db")
	db, err := OpenRuleDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	if _, err := db.BrokerSettings(); err == nil {
		t.Fatal("reading missing broker settings succeeded")
	}
	profiles := []managedapps.ChildProfile{{SID: "S-1-5-21-100-200-300-1001"}}
	if err := db.ImportProfiles(profiles); err != nil {
		t.Fatal(err)
	}
	settings := BrokerSettings{
		ExeEnforcementMode: "AuditOnly",
		Baseline: []string{
			`%WINDIR%\explorer.exe`,
			`C:\Program Files\GoScreenTime\sessionhelper.exe`,
		},
		CloseHelperPath:        `C:\Program Files\GoScreenTime\sessionhelper.exe`,
		RestartObservationPipe: `\\.\pipe\go-screen-time-observations`,
	}
	if err := db.SaveBrokerSettings(settings); err != nil {
		t.Fatalf("save broker settings: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := OpenRuleDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	got, err := reopened.BrokerSettings()
	if err != nil || !reflect.DeepEqual(got, settings) {
		t.Fatalf("broker settings after reopen = %+v, error = %v, want %+v", got, err, settings)
	}
	savedProfiles, err := reopened.Profiles()
	if err != nil || !reflect.DeepEqual(savedProfiles, profiles) {
		t.Fatalf("profiles after saving broker settings = %+v, error = %v, want %+v", savedProfiles, err, profiles)
	}
}

func TestRuleDatabaseUpdatesSnapshotWithoutWebsiteField(t *testing.T) {
	// This is the exact JSON written before managedapps.App had a Websites field.
	const legacy = `[{"SID":"S-1-5-21-100-200-300-1001","Apps":[{"ID":"firefox","ExecutablePaths":["C:\\Firefox\\firefox.exe"],"Policy":null}],"BreakRule":{"After":0,"Duration":0},"DailyBudget":null}]`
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
	if _, err := db.db.Exec("INSERT INTO rule_snapshot (id, profiles_json) VALUES (1, ?)", legacy); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db = open()
	current, err := db.Profiles()
	if err != nil {
		t.Fatal(err)
	}
	if len(current) != 1 || len(current[0].Apps) != 1 || len(current[0].Apps[0].Websites) != 0 {
		t.Fatalf("legacy profiles = %#v, want one browser without website rules", current)
	}
	replacement := []managedapps.ChildProfile{{
		SID: current[0].SID,
		Apps: []managedapps.App{{
			ID: "firefox", ExecutablePaths: []string{`C:\Firefox\firefox.exe`},
			Websites: []managedapps.Website{{ID: "school", Hostname: "schule.example"}},
		}},
	}}
	if err := db.ReplaceProfiles(current, replacement); err != nil {
		t.Fatalf("add a website to the current legacy snapshot: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := open().Profiles()
	if err != nil || !reflect.DeepEqual(got, replacement) {
		t.Fatalf("profiles after reopen = %#v, error = %v, want %#v", got, err, replacement)
	}
}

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
				{
					ID: "firefox", ExecutablePaths: []string{`C:\Firefox\firefox.exe`},
					Websites: []managedapps.Website{
						{ID: "school", Hostname: "schule.example"},
						{
							ID: "media", Hostname: "video.example",
							Policy: &policy.AppAccessPolicy{
								Schedule: policy.UsageSchedule{
									WeekdayWindows: []policy.UsageWindow{window(14, 30, 19, 0)},
									WeekendWindows: []policy.UsageWindow{window(10, 0, 24, 0)},
								},
								SharedBudget: budget,
								AppLimit:     &policy.AppDailyLimit{Limit: 30 * time.Minute},
								BreakRule:    breakRule,
							},
						},
					},
				},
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
