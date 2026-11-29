package control

import (
	"testing"
	"time"
)

func TestWarningTrackerUsesEarliestStopAndWarnsOncePerThreshold(t *testing.T) {
	var warnings WarningTracker
	target := WarningTarget{ChildID: "child-a", AppID: "game-a"}
	start := time.Date(2026, time.November, 27, 15, 0, 0, 0, time.UTC)
	deadline := start.Add(3 * time.Minute)

	stops := []StopDeadline{
		{At: deadline.Add(time.Minute), Reason: StopSchedule},
		{At: deadline.Add(30 * time.Second), Reason: StopBudget},
		{At: deadline, Reason: StopBreak},
	}

	tests := []struct {
		name      string
		at        time.Time
		want      Warning
		wantFound bool
	}{
		{"before first threshold", deadline.Add(-2*time.Minute - time.Second), Warning{}, false},
		{
			"two-minute warning", deadline.Add(-2 * time.Minute),
			Warning{Reason: StopBreak, Remaining: 2 * time.Minute, Threshold: 2 * time.Minute}, true,
		},
		{"same threshold again", deadline.Add(-90 * time.Second), Warning{}, false},
		{
			"thirty-second warning", deadline.Add(-30 * time.Second),
			Warning{Reason: StopBreak, Remaining: 30 * time.Second, Threshold: 30 * time.Second}, true,
		},
		{"same final warning again", deadline.Add(-5 * time.Second), Warning{}, false},
		{"at the stop", deadline, Warning{}, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, found := warnings.Update(target, tt.at, stops)
			if found != tt.wantFound || got != tt.want {
				t.Errorf("warning = (%+v, %t), want (%+v, %t)", got, found, tt.want, tt.wantFound)
			}
		})
	}
}

func TestWarningTrackerSkipsEarlierWarningWhenFirstSeenNearStop(t *testing.T) {
	var warnings WarningTracker
	target := WarningTarget{ChildID: "child-a", AppID: "game-a"}
	start := time.Date(2026, time.November, 27, 15, 0, 0, 0, time.UTC)
	stops := []StopDeadline{{At: start.Add(20 * time.Second), Reason: StopBudget}}

	got, found := warnings.Update(target, start, stops)
	want := Warning{Reason: StopBudget, Remaining: 20 * time.Second, Threshold: 30 * time.Second}
	if !found || got != want {
		t.Fatalf("warning = (%+v, %t), want (%+v, true)", got, found, want)
	}

	if got, found := warnings.Update(target, start.Add(5*time.Second), stops); found || got != (Warning{}) {
		t.Errorf("second observation returned an extra warning: %+v", got)
	}
}

func TestWarningTrackerReevaluatesAfterBonusExtendsBudget(t *testing.T) {
	var warnings WarningTracker
	target := WarningTarget{ChildID: "child-a", AppID: "game-a"}
	start := time.Date(2026, time.November, 27, 15, 0, 0, 0, time.UTC)

	before := []StopDeadline{{At: start.Add(90 * time.Second), Reason: StopBudget}}
	if _, found := warnings.Update(target, start, before); !found {
		t.Fatal("expected a warning before bonus time was granted")
	}

	after := []StopDeadline{{At: start.Add(4 * time.Minute), Reason: StopBudget}}
	if got, found := warnings.Update(target, start.Add(10*time.Second), after); found {
		t.Errorf("unexpected warning immediately after bonus grant: %+v", got)
	}

	got, found := warnings.Update(target, start.Add(2*time.Minute), after)
	want := Warning{Reason: StopBudget, Remaining: 2 * time.Minute, Threshold: 2 * time.Minute}
	if !found || got != want {
		t.Errorf("warning for extended budget = (%+v, %t), want (%+v, true)", got, found, want)
	}
}
