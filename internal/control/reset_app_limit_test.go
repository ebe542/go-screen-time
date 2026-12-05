package control

import (
	"errors"
	"testing"
	"time"

	"github.com/ebe542/go-screen-time/internal/managedapps"
	"github.com/ebe542/go-screen-time/internal/policy"
)

func TestActiveChildRulesRestoresBaseLimitAfterDeletion(t *testing.T) {
	for _, tt := range []struct {
		name    string
		hasBase bool
	}{
		{name: "configured limit", hasBase: true},
		{name: "shared budget only"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			profile, _ := activeRulesTestRegistry(t).Profile(activeRulesTestChild)
			if !tt.hasBase {
				profile.Apps[0].Policy.AppLimit = nil
			}
			base, err := managedapps.NewRegistry([]managedapps.ChildProfile{profile})
			if err != nil {
				t.Fatal(err)
			}
			deleteFailure := errors.New("database delete failed")
			deleteErr := deleteFailure
			deletes := 0
			active, err := NewActiveChildRulesWithOverrides(base, []policy.AppLimitOverride{
				{ChildID: activeRulesTestChild, AppID: "game", Limit: 15 * time.Minute},
			}, nil, func(childID, appID string) error {
				deletes++
				if childID != activeRulesTestChild || appID != "game" {
					t.Errorf("deleted override %q/%q, want %q/game", childID, appID, activeRulesTestChild)
				}
				return deleteErr
			})
			if err != nil {
				t.Fatal(err)
			}
			before, err := active.ChildRules(activeRulesTestChild)
			if err != nil || len(before.Apps) != 1 || before.Apps[0].Policy == nil ||
				before.Apps[0].Policy.AppLimitMinutes == nil || *before.Apps[0].Policy.AppLimitMinutes != 15 {
				t.Fatalf("initial active rules = %+v, %v, want the stored 15-minute limit", before, err)
			}
			request := AppLimitReset{ChildID: activeRulesTestChild, AppID: "game", ExpectedRevision: "stale"}
			if _, err := active.ResetAppLimit(request); !errors.Is(err, ErrChildRulesConflict) || deletes != 0 {
				t.Fatalf("stale reset = %v, deletes = %d, want conflict and no delete", err, deletes)
			}
			request.ExpectedRevision = before.Revision
			if _, err := active.ResetAppLimit(request); !errors.Is(err, deleteFailure) {
				t.Fatalf("failed reset = %v, want %v", err, deleteFailure)
			}
			unchanged, err := active.ChildRules(activeRulesTestChild)
			if err != nil || unchanged.Revision != before.Revision {
				t.Fatalf("rules after failed reset = %+v, %v, want the previous revision", unchanged, err)
			}

			deleteErr = nil
			got, err := active.ResetAppLimit(request)
			if err != nil || got.Revision == "" || got.Revision == before.Revision || deletes != 2 ||
				len(got.Apps) != 1 || got.Apps[0].Policy == nil {
				t.Fatalf("reset = %+v, %v, deletes = %d, want the base rules and a new revision", got, err, deletes)
			}
			limit := got.Apps[0].Policy.AppLimitMinutes
			if (!tt.hasBase && limit != nil) || (tt.hasBase && (limit == nil || *limit != 30)) {
				t.Error("reset did not restore the configured base limit or shared-budget-only policy")
			}
			assignment, found := active.Registry().Match(activeRulesTestChild, activeRulesTestPath)
			if !found || assignment.Policy == nil {
				t.Fatalf("active app after reset = %+v, want a time policy", assignment)
			}
			activeLimit := assignment.Policy.AppLimit
			if (!tt.hasBase && activeLimit != nil) || (tt.hasBase && (activeLimit == nil || activeLimit.Limit != 30*time.Minute)) {
				t.Error("access decisions see a different limit from the base policy")
			}
		})
	}
}
