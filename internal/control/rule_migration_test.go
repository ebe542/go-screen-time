package control

import (
	"strings"
	"testing"

	"github.com/ebe542/go-screen-time/internal/managedapps"
	"github.com/ebe542/go-screen-time/internal/policy"
)

func TestPrepareRuleMigrationPreservesEffectiveRules(t *testing.T) {
	const child = activeRulesTestChild
	const writer = `C:\School\writer.exe`
	base := activeRulesTestRegistry(t)
	stored := []policy.StoredAppRule{{
		ChildID: child, AppID: "writer",
		Definition: `{"id":"writer","executable_paths":["C:\\School\\writer.exe"]}`,
	}}
	overrides := []policy.AppLimitOverride{{ChildID: child, AppID: "game", Limit: 0}}

	for _, tt := range []struct {
		name        string
		brokerApps  []managedapps.App
		wantDetails []string
	}{
		{
			name: "matching rules include saved app and explicit zero limit",
			brokerApps: []managedapps.App{
				{ID: "game", ExecutablePaths: []string{activeRulesTestPath}},
				{ID: "writer", ExecutablePaths: []string{writer}},
			},
		},
		{
			name: "saved app missing from broker",
			brokerApps: []managedapps.App{
				{ID: "game", ExecutablePaths: []string{activeRulesTestPath}},
			},
			wantDetails: []string{child, "writer", "writer.exe"},
		},
		{
			name: "broker gives saved app a different path",
			brokerApps: []managedapps.App{
				{ID: "game", ExecutablePaths: []string{activeRulesTestPath}},
				{ID: "writer", ExecutablePaths: []string{`C:\School\other.exe`}},
			},
			wantDetails: []string{child, "writer", "writer.exe", "other.exe"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			broker, err := managedapps.NewRegistry([]managedapps.ChildProfile{{SID: child, Apps: tt.brokerApps}})
			if err != nil {
				t.Fatal(err)
			}
			migrated, err := PrepareRuleMigration(base, broker, stored, overrides)
			if len(tt.wantDetails) != 0 {
				if err == nil || migrated != nil {
					t.Fatalf("migration = %v, error = %v, want no rules on conflict", migrated, err)
				}
				for _, detail := range tt.wantDetails {
					if !strings.Contains(err.Error(), detail) {
						t.Errorf("error = %q, want %q", err, detail)
					}
				}
				return
			}
			if err != nil || migrated == nil {
				t.Fatalf("prepare migration: %v", err)
			}
			game, ok := migrated.Match(child, activeRulesTestPath)
			if !ok || game.Policy == nil || game.Policy.AppLimit == nil || game.Policy.AppLimit.Limit != 0 {
				t.Errorf("migrated game = %+v, want explicit zero app limit", game)
			}
			added, ok := migrated.Match(child, writer)
			if !ok || added.AppID != "writer" || added.Policy != nil {
				t.Errorf("migrated writer = %+v, want the stored unrestricted app", added)
			}
			if _, found := base.Match(child, writer); found {
				t.Error("migration changed the source registry")
			}
		})
	}
}
