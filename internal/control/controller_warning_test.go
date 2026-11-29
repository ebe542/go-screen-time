package control

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/ebe542/go-screen-time/internal/managedapps"
	"github.com/ebe542/go-screen-time/internal/policy"
)

func TestControllerWarnsBeforeBreakUsingRecordedUsage(t *testing.T) {
	registry := testControllerConfig(t)
	store := openControllerStore(t, filepath.Join(t.TempDir(), "usage.db"))
	defer store.Close()

	controller, err := NewController(registry, store, time.Hour)
	if err != nil {
		t.Fatalf("create controller: %v", err)
	}

	tests := []struct {
		name    string
		elapsed time.Duration
		path    string
		access  managedapps.AccessDecision
		warning *Warning
	}{
		{"start", 0, gameA, managedapps.AccessAllowed, nil},
		{
			"two minutes until break", 43 * time.Minute, gameA, managedapps.AccessAllowed,
			&Warning{Reason: StopBreak, Remaining: 2 * time.Minute, Threshold: 2 * time.Minute},
		},
		{
			"thirty seconds until break", 44*time.Minute + 30*time.Second, gameA, managedapps.AccessAllowed,
			&Warning{Reason: StopBreak, Remaining: 30 * time.Second, Threshold: 30 * time.Second},
		},
		{"no repeat", 44*time.Minute + 35*time.Second, gameA, managedapps.AccessAllowed, nil},
		{"break starts", 45 * time.Minute, gameA, managedapps.AccessBlocked, nil},
		{"school app stays available", 45 * time.Minute, writer, managedapps.AccessAllowed, nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertControllerWarning(t, controller, tt.elapsed, tt.path, tt.access, tt.warning)
		})
	}
}

func TestControllerMovesBudgetWarningAfterStoredBonusGrant(t *testing.T) {
	registry, err := managedapps.NewRegistry([]managedapps.ChildProfile{{
		SID: childSID,
		Apps: []managedapps.App{{
			ID:              "game-a",
			ExecutablePaths: []string{gameA},
			Policy: &policy.AppAccessPolicy{
				Schedule: policy.UsageSchedule{
					WeekdayWindows: []policy.UsageWindow{forecastWindow(t, 0, 0, 24, 0)},
				},
				SharedBudget: policy.DailyBudget{WeekdayLimit: 5 * time.Minute},
			},
		}},
	}})
	if err != nil {
		t.Fatalf("create registry: %v", err)
	}

	store := openControllerStore(t, filepath.Join(t.TempDir(), "usage.db"))
	defer store.Close()
	controller, err := NewController(registry, store, time.Hour)
	if err != nil {
		t.Fatalf("create controller: %v", err)
	}

	budgetWarning := &Warning{
		Reason: StopBudget, Remaining: 2 * time.Minute, Threshold: 2 * time.Minute,
	}

	assertControllerWarning(t, controller, 0, gameA, managedapps.AccessAllowed, nil)
	assertControllerWarning(t, controller, 3*time.Minute, gameA, managedapps.AccessAllowed, budgetWarning)

	if err := store.GrantBonus(childSID, "", start.Add(3*time.Minute), 2*time.Minute); err != nil {
		t.Fatalf("grant shared bonus: %v", err)
	}

	assertControllerWarning(t, controller, 4*time.Minute, gameA, managedapps.AccessAllowed, nil)
	assertControllerWarning(t, controller, 5*time.Minute, gameA, managedapps.AccessAllowed, budgetWarning)
	assertControllerWarning(t, controller, 7*time.Minute, gameA, managedapps.AccessBlocked, nil)
}

func assertControllerWarning(
	t *testing.T,
	controller *Controller,
	elapsed time.Duration,
	path string,
	wantAccess managedapps.AccessDecision,
	wantWarning *Warning,
) {
	t.Helper()

	observation := foregroundObservation(0, path)
	observation.At = start.Add(elapsed)

	got, err := controller.ProcessWithWarning(observation)
	if err != nil {
		t.Fatalf("process observation at +%s: %v", elapsed, err)
	}
	if got.Access != wantAccess {
		t.Errorf("access at +%s = %q, want %q", elapsed, got.Access, wantAccess)
	}
	if wantWarning == nil {
		if got.Warning != nil {
			t.Errorf("unexpected warning at +%s: %+v", elapsed, *got.Warning)
		}
		return
	}
	if got.Warning == nil || *got.Warning != *wantWarning {
		t.Errorf("warning at +%s = %+v, want %+v", elapsed, got.Warning, wantWarning)
	}
}
