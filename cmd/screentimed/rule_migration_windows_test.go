package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ebe542/go-screen-time/internal/control"
	"github.com/ebe542/go-screen-time/internal/managedapps"
	"github.com/ebe542/go-screen-time/internal/policy"
	"github.com/ebe542/go-screen-time/internal/storage/sqlite"
)

func TestInitializeRulesUsesProfilesAndTechnicalBrokerSettings(t *testing.T) {
	const child = "S-1-5-21-100-200-300-1001"
	const profiles = `{"children":[{"sid":"S-1-5-21-100-200-300-1001",
		"daily_budget":{"weekday_minutes":120,"weekend_minutes":180},
		"apps":[{"id":"game","executable_paths":["C:\\Games\\game.exe"],
		"policy":{"weekday_windows":[{"start":"14:00","end":"19:00"}],"app_limit_minutes":30}}]}]}`
	const broker = `{"exe_enforcement_mode":"AuditOnly","baseline":["%WINDIR%\\explorer.exe"]}`
	const parent = "S-1-5-21-100-200-300-1002"
	verifier, err := control.HashParentPassword("test parent password")
	if err != nil {
		t.Fatal(err)
	}
	withObservation := strings.TrimSuffix(profiles, "}") + fmt.Sprintf(`,
		"parents":{"allowed_sids":[%q],"password_verifier":%q},
		"bonus":{"pc_id":"test-pc","pc_private_key_file":"keys/pc.key",
			"trusted_parent_key_files":["keys/parent.pub","C:/Protected/other.pub"]}}`, parent, verifier)

	for _, tt := range []struct {
		name        string
		profiles    string
		broker      string
		initialized bool
		observation bool
	}{
		{name: "without optional observation settings", profiles: profiles, broker: broker, initialized: true},
		{name: "with parents and bonus", profiles: withObservation, broker: broker, initialized: true, observation: true},
		{name: "invalid executable path", profiles: `{"children":[{"sid":"S-1-5-21-100-200-300-1001","apps":[{"id":"game","executable_paths":["C:\\Games\\*.exe"]}]}]}`, broker: broker},
		{name: "unsupported enforcement mode", profiles: profiles, broker: `{"exe_enforcement_mode":"Enforced","baseline":["%WINDIR%\\explorer.exe"]}`},
		{name: "unsafe baseline", profiles: profiles, broker: `{"baseline":["%WINDIR%\\*.exe"]}`},
		{name: "duplicate enrollment source", profiles: profiles, broker: `{"baseline":["%WINDIR%\\explorer.exe"],"children":[{"sid":"S-1-5-21-100-200-300-1001","apps":[]}]}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			profilePath := filepath.Join(dir, "profiles.json")
			brokerPath := filepath.Join(dir, "broker.json")
			rulePath := filepath.Join(dir, "rules.db")
			for path, contents := range map[string]string{profilePath: tt.profiles, brokerPath: tt.broker} {
				if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			err := initializeRules(profilePath, brokerPath, rulePath)
			if !tt.initialized {
				if err == nil {
					t.Fatal("initialization accepted invalid settings")
				}
				if _, err := os.Stat(rulePath); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("destination after rejected initialization: %v, want no database", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("initialize rules: %v", err)
			}
			if err := initializeRules(profilePath, brokerPath, rulePath); err == nil {
				t.Fatal("second initialization overwrote the rule database")
			}

			db, err := sqlite.OpenRuleDatabase(rulePath)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			got, err := db.Profiles()
			if err != nil || len(got) != 1 || got[0].SID != child || len(got[0].Apps) != 1 {
				t.Fatalf("stored profiles = %+v, error = %v, want the configured child and app", got, err)
			}
			app := got[0].Apps[0]
			if app.ID != "game" || len(app.ExecutablePaths) != 1 || app.ExecutablePaths[0] != `C:\Games\game.exe` ||
				app.Policy == nil || app.Policy.AppLimit == nil || app.Policy.AppLimit.Limit != 30*time.Minute {
				t.Fatalf("stored app = %+v, want the configured path and 30-minute limit", app)
			}
			settings, err := db.BrokerSettings()
			if err != nil || settings.ExeEnforcementMode != "AuditOnly" ||
				len(settings.Baseline) != 1 || settings.Baseline[0] != `%WINDIR%\explorer.exe` {
				t.Fatalf("stored broker settings = %+v, error = %v, want AuditOnly and the configured baseline", settings, err)
			}
			want := sqlite.ObservationSettings{}
			if tt.observation {
				want.Parents = &sqlite.ParentSettings{AllowedSIDs: []string{parent}, PasswordVerifier: verifier}
				want.Bonus = &sqlite.BonusSettings{
					PCID: "test-pc", PCPrivateKeyFile: filepath.Join(dir, "keys", "pc.key"),
					TrustedParentKeyFiles: []string{filepath.Join(dir, "keys", "parent.pub"), filepath.Clean(`C:\Protected\other.pub`)},
				}
			}
			observation, err := db.ObservationSettings()
			if err != nil || !reflect.DeepEqual(observation, want) {
				t.Fatalf("stored observation settings = %+v, error = %v, want %+v", observation, err, want)
			}
		})
	}
}

func TestRunRuleInitializationCommandRequiresThreePaths(t *testing.T) {
	for _, tt := range []struct {
		name string
		args []string
		ok   bool
	}{
		{name: "three paths", args: []string{"-profiles", "profiles.json", "-broker", "broker.json", "-rules-db", "rules.db"}, ok: true},
		{name: "missing profiles", args: []string{"-broker", "broker.json", "-rules-db", "rules.db"}},
		{name: "blank broker path", args: []string{"-profiles", "profiles.json", "-broker", " ", "-rules-db", "rules.db"}},
		{name: "missing destination", args: []string{"-profiles", "profiles.json", "-broker", "broker.json"}},
		{name: "extra positional argument", args: []string{"-profiles", "profiles.json", "-broker", "broker.json", "-rules-db", "rules.db", "extra"}},
		{name: "legacy usage flag", args: []string{"-profiles", "profiles.json", "-broker", "broker.json", "-rules-db", "rules.db", "-usage-db", "usage.db"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			initErr := errors.New("test initialization failed")
			err := runRuleInitializationCommand(tt.args, func(profiles, broker, rules string) error {
				calls++
				for i, got := range []string{profiles, broker, rules} {
					want, err := filepath.Abs(tt.args[i*2+1])
					if err != nil {
						t.Fatal(err)
					}
					if got != want {
						t.Errorf("path %d = %q, want %q", i, got, want)
					}
				}
				return initErr
			})
			if tt.ok {
				if calls != 1 || !errors.Is(err, initErr) {
					t.Fatalf("calls = %d, error = %v, want one call and initialization error", calls, err)
				}
			} else if calls != 0 || err == nil {
				t.Fatalf("calls = %d, error = %v, want argument rejection before initialization", calls, err)
			}
		})
	}
}

func TestRunRuleMigrationCommandRequiresFourPaths(t *testing.T) {
	flags := []string{"-profiles", "profiles.json", "-broker", "broker.json", "-usage-db", "usage.db", "-rules-db", "rules.db"}
	var want [4]string
	for i := range want {
		path, err := filepath.Abs(flags[i*2+1])
		if err != nil {
			t.Fatal(err)
		}
		want[i] = path
	}
	for _, tt := range []struct {
		name string
		args []string
		ok   bool
	}{
		{name: "four paths", args: flags, ok: true},
		{name: "missing destination", args: flags[:6]},
		{name: "missing source", args: flags[2:]},
		{name: "extra positional argument", args: append(append([]string{}, flags...), "extra")},
		{name: "unknown flag", args: append(append([]string{}, flags...), "-extra")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			err := runRuleMigrationCommand(tt.args, func(profiles, broker, usage, rules string) error {
				calls++
				if got := [4]string{profiles, broker, usage, rules}; got != want {
					t.Errorf("migration paths = %q, want %q", got, want)
				}
				return nil
			})
			if (err == nil) != tt.ok || (calls == 1) != tt.ok {
				t.Errorf("migration command error = %v, calls = %d, want valid = %t", err, calls, tt.ok)
			}
		})
	}
}

func TestMigrateLegacyRulesWritesVerifiedProfilesOnce(t *testing.T) {
	const child = "S-1-5-21-100-200-300-1001"
	dir := t.TempDir()
	profilePath := filepath.Join(dir, "profiles.json")
	brokerPath := filepath.Join(dir, "broker.json")
	usagePath := filepath.Join(dir, "usage.db")
	rulePath := filepath.Join(dir, "rules.db")
	write := func(path, contents string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(path string) []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	write(profilePath, `{"children":[{"sid":"S-1-5-21-100-200-300-1001",
		"daily_budget":{"weekday_minutes":120,"weekend_minutes":180},
		"apps":[{"id":"game","executable_paths":["C:\\Games\\game.exe"],
		"policy":{"weekday_windows":[{"start":"14:00","end":"19:00"}],"app_limit_minutes":30}}]}]}`)

	usage, err := sqlite.Open(usagePath, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = usage.Close() })
	if err := usage.InsertAppRule(policy.StoredAppRule{
		ChildID: child, AppID: "writer",
		Definition: `{"id":"writer","executable_paths":["C:\\School\\writer.exe"]}`,
	}); err != nil {
		t.Fatal(err)
	}
	if err := usage.SaveAppLimitOverride(child, "game", 0); err != nil {
		t.Fatal(err)
	}
	if err := usage.Close(); err != nil {
		t.Fatal(err)
	}
	usageBefore := read(usagePath)

	write(brokerPath, `{"baseline":["%WINDIR%\\explorer.exe"],
		"children":[{"sid":"S-1-5-21-100-200-300-1001",
		"apps":[{"id":"game","executable_paths":["C:\\Games\\game.exe"]}]}]}`)
	if err := migrateLegacyRules(profilePath, brokerPath, usagePath, rulePath); err == nil {
		t.Fatal("migration accepted a stored app missing from broker enrollment")
	}
	if _, err := os.Stat(rulePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("inspect destination after conflict: %v, want the file to be absent", err)
	}

	write(brokerPath, `{"baseline":["%WINDIR%\\explorer.exe"],
		"children":[{"sid":"S-1-5-21-100-200-300-1001","apps":[
		{"id":"game","executable_paths":["C:\\Games\\game.exe"]},
		{"id":"writer","executable_paths":["C:\\School\\writer.exe"]}]}]}`)
	profileBefore, brokerBefore := read(profilePath), read(brokerPath)
	if err := migrateLegacyRules(profilePath, brokerPath, usagePath, rulePath); err != nil {
		t.Fatalf("migrate verified rules: %v", err)
	}
	if err := migrateLegacyRules(profilePath, brokerPath, usagePath, rulePath); err == nil {
		t.Fatal("migration accepted a second import")
	}
	if !bytes.Equal(usageBefore, read(usagePath)) ||
		!bytes.Equal(profileBefore, read(profilePath)) ||
		!bytes.Equal(brokerBefore, read(brokerPath)) {
		t.Error("migration changed one of the source files")
	}

	rules, err := sqlite.OpenRuleDatabase(rulePath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rules.Close() })
	profiles, err := rules.Profiles()
	if err != nil {
		t.Fatal(err)
	}
	registry, err := managedapps.NewRegistry(profiles)
	if err != nil {
		t.Fatal(err)
	}
	game, ok := registry.Match(child, `C:\Games\game.exe`)
	if !ok || game.Policy == nil || game.Policy.AppLimit == nil || game.Policy.AppLimit.Limit != 0 {
		t.Errorf("migrated game = %+v, want an explicit zero app limit", game)
	}
	writer, ok := registry.Match(child, `C:\School\writer.exe`)
	if !ok || writer.AppID != "writer" || writer.Policy != nil {
		t.Errorf("migrated writer = %+v, want the stored unrestricted app", writer)
	}
}
