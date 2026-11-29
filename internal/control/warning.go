package control

import "time"

const earlyWarningThreshold = 2 * time.Minute

// StopReason identifies the rule expected to end the current usage.
type StopReason string

const (
	StopSchedule StopReason = "schedule"
	StopBudget   StopReason = "budget"
	StopBreak    StopReason = "break"
)

// StopDeadline is the predicted time at which one rule will block access.
type StopDeadline struct {
	At     time.Time
	Reason StopReason
}

// WarningTarget identifies the child and app receiving a warning.
type WarningTarget struct {
	ChildID string
	AppID   string
}

// Warning describes an upcoming stop and the warning threshold it reached.
type Warning struct {
	Reason    StopReason
	Remaining time.Duration
	Threshold time.Duration
}

type warningProgress struct {
	stop      StopDeadline
	threshold time.Duration
}

// WarningTracker emits each warning threshold once per predicted stop.
// Its zero value is ready to use.
type WarningTracker struct {
	progress map[WarningTarget]warningProgress
}

// Update evaluates the earliest deadline and returns a new warning if due.
func (w *WarningTracker) Update(
	target WarningTarget,
	at time.Time,
	stops []StopDeadline,
) (Warning, bool) {
	var earliest StopDeadline
	for _, stop := range stops {
		if stop.At.IsZero() {
			continue
		}
		if earliest.At.IsZero() || stop.At.Before(earliest.At) {
			earliest = stop
		}
	}
	if earliest.At.IsZero() || !at.Before(earliest.At) {
		delete(w.progress, target)
		return Warning{}, false
	}

	current := w.progress[target]
	if current.stop.Reason != earliest.Reason || !current.stop.At.Equal(earliest.At) {
		delete(w.progress, target)
		current = warningProgress{stop: earliest}
	}

	remaining := earliest.At.Sub(at)
	var threshold time.Duration
	switch {
	case remaining <= 30*time.Second:
		threshold = 30 * time.Second
	case remaining <= 2*time.Minute:
		threshold = 2 * time.Minute
	default:
		return Warning{}, false
	}

	if current.threshold != 0 && threshold >= current.threshold {
		return Warning{}, false
	}
	if w.progress == nil {
		w.progress = make(map[WarningTarget]warningProgress)
	}
	current.threshold = threshold
	w.progress[target] = current

	return Warning{
		Reason:    earliest.Reason,
		Remaining: remaining,
		Threshold: threshold,
	}, true
}
