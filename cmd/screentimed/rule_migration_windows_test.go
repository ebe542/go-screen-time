package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ebe542/go-screen-time/internal/managedapps"
	"github.com/ebe542/go-screen-time/internal/policy"
	"github.com/ebe542/go-screen-time/internal/storage/sqlite"
)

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
