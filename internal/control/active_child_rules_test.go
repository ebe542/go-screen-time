package control

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ebe542/go-screen-time/internal/managedapps"
	"github.com/ebe542/go-screen-time/internal/policy"
)

const activeRulesTestChild = "S-1-5-21-100-200-300-1002"
const activeRulesTestPath = `C:\Games\game.exe`

func TestActiveChildRulesPublishesOnlySavedLimits(t *testing.T) {
	base := activeRulesTestRegistry(t)
	writeErr := errors.New("database write failed")
	saveErr := writeErr
	var saved []policy.AppLimitOverride
	active := NewActiveChildRules(base, func(childID, appID string, limit time.Duration) error {
		saved = append(saved, policy.AppLimitOverride{ChildID: childID, AppID: appID, Limit: limit})
		return saveErr
	})
	before, err := active.ChildRules(activeRulesTestChild)
	if err != nil {
		t.Fatal(err)
	}
	update := AppLimitUpdate{ChildID: activeRulesTestChild, AppID: "game", LimitMinutes: 0, ExpectedRevision: before.Revision}
	if _, err := active.UpdateAppLimit(update); !errors.Is(err, writeErr) {
		t.Fatalf("failed update error = %v, want %v", err, writeErr)
	}
	afterFailure, err := active.ChildRules(activeRulesTestChild)
	if err != nil || afterFailure.Revision != before.Revision || active.Registry() != base {
		t.Fatalf("failed update changed active rules: %+v, %v", afterFailure, err)
	}

	saveErr = nil
	updated, err := active.UpdateAppLimit(update)
	if err != nil || updated.Revision == "" || updated.Revision == before.Revision {
		t.Fatalf("successful update = %+v, %v, want a new revision", updated, err)
	}
	if assignment, ok := active.Registry().Match(activeRulesTestChild, activeRulesTestPath); !ok ||
		assignment.Policy == nil || assignment.Policy.AppLimit == nil || assignment.Policy.AppLimit.Limit != 0 {
		t.Fatalf("active app after save = %+v, want explicit zero limit", assignment)
	}
	if got, err := active.ChildRules(activeRulesTestChild); err != nil || got.Revision != updated.Revision {
		t.Fatalf("read after update = %+v, %v, want revision %q", got, err, updated.Revision)
	}
	if _, err := active.UpdateAppLimit(update); !errors.Is(err, ErrChildRulesConflict) {
		t.Errorf("stale update error = %v, want revision conflict", err)
	}
	wantSaved := policy.AppLimitOverride{ChildID: activeRulesTestChild, AppID: "game", Limit: 0}
	if len(saved) != 2 || saved[0] != wantSaved || saved[1] != wantSaved {
		t.Errorf("save attempts = %+v, want failed and successful attempts only", saved)
	}
}

func TestActiveChildRulesAcceptsOneConcurrentUpdatePerRevision(t *testing.T) {
	var writes atomic.Int32
	active := NewActiveChildRules(activeRulesTestRegistry(t), func(string, string, time.Duration) error {
		writes.Add(1)
		return nil
	})
	before, err := active.ChildRules(activeRulesTestChild)
	if err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, minutes := range []int64{10, 20} {
		go func() {
			<-start
			_, err := active.UpdateAppLimit(AppLimitUpdate{
				ChildID: activeRulesTestChild, AppID: "game", LimitMinutes: minutes, ExpectedRevision: before.Revision,
			})
			results <- err
		}()
	}
	close(start)
	var succeeded, conflicts int
	for range 2 {
		select {
		case err := <-results:
			switch {
			case err == nil:
				succeeded++
			case errors.Is(err, ErrChildRulesConflict):
				conflicts++
			default:
				t.Errorf("unexpected update error: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("concurrent update did not return")
		}
	}
	if succeeded != 1 || conflicts != 1 || writes.Load() != 1 {
		t.Errorf("successes = %d, conflicts = %d, saves = %d, want one of each", succeeded, conflicts, writes.Load())
	}
}

func activeRulesTestRegistry(t *testing.T) *managedapps.Registry {
	t.Helper()
	registry, err := managedapps.NewRegistry([]managedapps.ChildProfile{{
		SID: activeRulesTestChild, Apps: []managedapps.App{{
			ID: "game", ExecutablePaths: []string{activeRulesTestPath}, Policy: &policy.AppAccessPolicy{
				AppLimit: &policy.AppDailyLimit{Limit: 30 * time.Minute},
			},
		}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return registry
}
