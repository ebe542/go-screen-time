// Package policy evaluates access rules for managed apps.
// It determines whether a given local time falls within a usage window.
package policy

import (
	"encoding/json"
	"fmt"
	"time"
)

type UsageWindow struct {
	startMinute int
	endMinute   int
}

// NewUsageWindow creates a window with an inclusive start and exclusive end.
func NewUsageWindow(start, end TimeOfDay) (UsageWindow, error) {
	if start.minutes >= end.minutes {
		return UsageWindow{}, fmt.Errorf("usage window start must precede its end")
	}

	return UsageWindow{
		startMinute: start.minutes,
		endMinute:   end.minutes,
	}, nil
}

func (w UsageWindow) Allows(at time.Time) bool {
	minute := at.Hour()*60 + at.Minute()
	return w.startMinute <= minute && minute < w.endMinute
}

// ClockBounds returns the inclusive start and exclusive end in HH:MM format.
func (w UsageWindow) ClockBounds() (start, end string) {
	return fmt.Sprintf("%02d:%02d", w.startMinute/60, w.startMinute%60),
		fmt.Sprintf("%02d:%02d", w.endMinute/60, w.endMinute%60)
}
func (w UsageWindow) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Start int `json:"start_minute"`
		End   int `json:"end_minute"`
	}{Start: w.startMinute, End: w.endMinute})
}

func (w *UsageWindow) UnmarshalJSON(data []byte) error {
	var bounds struct {
		Start *int `json:"start_minute"`
		End   *int `json:"end_minute"`
	}
	if err := json.Unmarshal(data, &bounds); err != nil {
		return err
	}
	if bounds.Start == nil || bounds.End == nil {
		return fmt.Errorf("usage window requires a start and end minute")
	}

	start, err := NewTimeOfDay(*bounds.Start/60, *bounds.Start%60)
	if err != nil {
		return err
	}
	end, err := NewTimeOfDay(*bounds.End/60, *bounds.End%60)
	if err != nil {
		return err
	}
	window, err := NewUsageWindow(start, end)
	if err != nil {
		return err
	}
	*w = window
	return nil
}
