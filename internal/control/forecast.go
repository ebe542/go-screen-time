package control

import (
	"time"

	"github.com/ebe542/go-screen-time/internal/policy"
	"github.com/ebe542/go-screen-time/internal/usage"
)

// PredictStops returns the stops expected within the warning horizon
// if the current app remains in use.
func PredictStops(
	at time.Time,
	appID string,
	access policy.AppAccessPolicy,
	used usage.BudgetUsage,
	bonuses usage.AppBonuses,
	breakState policy.BreakState,
) []StopDeadline {
	until := at.Add(earlyWarningThreshold)
	candidates := [...]StopDeadline{
		{At: predictScheduleStop(at, until, access.Schedule), Reason: StopSchedule},
		{At: usage.PredictBudgetStop(at, until, appID, access, used, bonuses), Reason: StopBudget},
		{At: predictBreakStop(at, until, access.BreakRule, breakState), Reason: StopBreak},
	}

	var stops []StopDeadline
	for _, candidate := range candidates {
		if !candidate.At.IsZero() {
			stops = append(stops, candidate)
		}
	}
	return stops
}

func predictScheduleStop(at, until time.Time, schedule policy.UsageSchedule) time.Time {
	if !schedule.Allows(at) {
		return at
	}

	sinceMinute := time.Duration(at.Second())*time.Second + time.Duration(at.Nanosecond())
	next := at.Add(time.Minute - sinceMinute)
	for boundary := next; !boundary.After(until); boundary = boundary.Add(time.Minute) {
		if !schedule.Allows(boundary) {
			return boundary
		}
	}
	return time.Time{}
}

func predictBreakStop(
	at, until time.Time,
	rule policy.BreakRule,
	state policy.BreakState,
) time.Time {
	if rule.After <= 0 || rule.Duration <= 0 {
		return time.Time{}
	}
	if !state.StartedAt.IsZero() {
		if rule.IsActive(at, state.StartedAt) {
			return at
		}
		state.Used = 0
	}

	stop := at.Add(max(rule.After-state.Used, 0))
	if stop.After(until) {
		return time.Time{}
	}
	return stop
}
