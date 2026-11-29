package control

import (
	"testing"
	"time"

	"github.com/ebe542/go-screen-time/internal/policy"
	"github.com/ebe542/go-screen-time/internal/usage"
)

func TestPredictStopsUsesEndOfContinuousScheduleAndBreakThreshold(t *testing.T) {
	at := time.Date(2026, time.November, 27, 15, 0, 0, 0, time.UTC)
	access := policy.AppAccessPolicy{
		Schedule: policy.UsageSchedule{
			WeekdayWindows: []policy.UsageWindow{
				forecastWindow(t, 14, 0, 15, 1),
				forecastWindow(t, 15, 1, 15, 2),
			},
		},
		SharedBudget: policy.DailyBudget{WeekdayLimit: time.Hour},
		BreakRule:    policy.BreakRule{After: 45 * time.Minute, Duration: 10 * time.Minute},
	}

	stops := PredictStops(at, "game", access, usage.BudgetUsage{}, usage.AppBonuses{},
		policy.BreakState{Used: 44 * time.Minute})

	assertForecastStop(t, stops, StopSchedule, at.Add(2*time.Minute))
	assertForecastStop(t, stops, StopBreak, at.Add(time.Minute))
	assertForecastStop(t, stops, StopBudget, time.Time{})

	var tracker WarningTracker
	warning, found := tracker.Update(
		WarningTarget{ChildID: "child-a", AppID: "game"}, at, stops,
	)
	if !found || warning.Reason != StopBreak || warning.Remaining != time.Minute {
		t.Errorf("warning = (%+v, %t), want a break warning with 1m remaining", warning, found)
	}
}

func TestPredictStopsUsesRemainingSharedAndAppBonus(t *testing.T) {
	at := time.Date(2026, time.November, 27, 15, 0, 0, 0, time.UTC)
	midnight := time.Date(2026, time.November, 28, 0, 0, 0, 0, time.UTC)
	access := policy.AppAccessPolicy{
		Schedule: policy.UsageSchedule{
			WeekdayWindows: []policy.UsageWindow{forecastWindow(t, 0, 0, 24, 0)},
		},
		SharedBudget: policy.DailyBudget{WeekdayLimit: time.Hour},
		AppLimit:     &policy.AppDailyLimit{Limit: 30 * time.Minute},
	}
	used := usage.BudgetUsage{
		SharedRegular: time.Hour - 10*time.Second,
		AppRegular:    30*time.Minute - 15*time.Second,
		AppBonus:      15 * time.Second,
	}
	bonuses := usage.AppBonuses{
		Shared: usage.SharedBonusAllowance{
			Granted: 20 * time.Second, ExpiresAt: midnight,
		},
		App: usage.AppBonusAllowance{
			AppID: "game", Granted: 90 * time.Second, ExpiresAt: midnight,
		},
	}

	tests := []struct {
		name        string
		appID       string
		hasAppLimit bool
		want        time.Duration
	}{
		{"app cap then app bonus", "game", true, 90 * time.Second},
		{"shared budget and both bonuses", "game", false, 105 * time.Second},
		{"other app cannot use the app bonus", "other", true, 15 * time.Second},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			appAccess := access
			if !tt.hasAppLimit {
				appAccess.AppLimit = nil
			}
			stops := PredictStops(at, tt.appID, appAccess, used, bonuses, policy.BreakState{})
			assertForecastStop(t, stops, StopBudget, at.Add(tt.want))
		})
	}
}

func TestPredictStopsUsesFreshBudgetAtLocalMidnight(t *testing.T) {
	local := time.FixedZone("UTC+1", 60*60)
	midnight := time.Date(2026, time.November, 28, 0, 0, 0, 0, local)
	at := midnight.Add(-30 * time.Second)

	access := policy.AppAccessPolicy{
		Schedule: policy.UsageSchedule{
			WeekdayWindows: []policy.UsageWindow{forecastWindow(t, 23, 0, 24, 0)},
			WeekendWindows: []policy.UsageWindow{forecastWindow(t, 0, 0, 0, 1)},
		},
		SharedBudget: policy.DailyBudget{
			WeekdayLimit: time.Minute,
			WeekendLimit: 2 * time.Minute,
		},
	}
	used := usage.BudgetUsage{SharedRegular: 30 * time.Second}

	stops := PredictStops(at, "game", access, used, usage.AppBonuses{}, policy.BreakState{})

	assertForecastStop(t, stops, StopSchedule, midnight.Add(time.Minute))
	assertForecastStop(t, stops, StopBudget, time.Time{})

	// With no Saturday budget there is instead a real budget stop at midnight.
	access.SharedBudget.WeekendLimit = 0
	stops = PredictStops(at, "game", access, used, usage.AppBonuses{}, policy.BreakState{})
	assertForecastStop(t, stops, StopBudget, midnight)
}

func forecastWindow(t *testing.T, startHour, startMinute, endHour, endMinute int) policy.UsageWindow {
	t.Helper()
	start, err := policy.NewTimeOfDay(startHour, startMinute)
	if err != nil {
		t.Fatalf("create window start: %v", err)
	}
	end, err := policy.NewTimeOfDay(endHour, endMinute)
	if err != nil {
		t.Fatalf("create window end: %v", err)
	}
	window, err := policy.NewUsageWindow(start, end)
	if err != nil {
		t.Fatalf("create window: %v", err)
	}
	return window
}

func assertForecastStop(t *testing.T, stops []StopDeadline, reason StopReason, want time.Time) {
	t.Helper()
	var got time.Time
	for _, stop := range stops {
		if stop.Reason == reason {
			got = stop.At
			break
		}
	}
	if !got.Equal(want) {
		t.Errorf("%s stop = %v, want %v", reason, got, want)
	}
}
