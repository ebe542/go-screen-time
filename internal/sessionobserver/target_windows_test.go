package sessionobserver

import (
	"errors"
	"testing"
	"time"

	"github.com/ebe542/go-screen-time/internal/tracking"
)

func TestCaptureObservationWithTarget(t *testing.T) {
	at := time.Unix(100, 0)
	target := WindowTarget{Handle: 10, PID: 20, ProcessCreatedAt: 30}
	valid := ForegroundProcess{SessionID: "1", SID: "child", ExecutablePath: `C:\Apps\game.exe`, Target: target}
	withoutTarget := valid
	withoutTarget.Target = WindowTarget{Handle: 10, PID: 20}
	foreign := valid
	foreign.SID = "other"
	readErr := errors.New("foreground query failed")

	tests := []struct {
		name       string
		state      SessionState
		process    ForegroundProcess
		err        error
		wantState  tracking.ObservationState
		wantTarget WindowTarget
		wantCalls  int
	}{
		{name: "active observation", state: SessionActive, process: valid, wantState: tracking.ObservationForeground, wantTarget: target, wantCalls: 1},
		{name: "missing creation time", state: SessionActive, process: withoutTarget, wantState: tracking.ObservationForeground, wantCalls: 1},
		{name: "different user", state: SessionActive, process: foreign, wantState: tracking.ObservationUnavailable, wantCalls: 1},
		{name: "failed query", state: SessionActive, process: valid, err: readErr, wantState: tracking.ObservationUnavailable, wantCalls: 1},
		{name: "inactive session", state: SessionInactive, process: valid, wantState: tracking.ObservationInactive},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			source := foregroundSourceFunc(func() (ForegroundProcess, error) {
				calls++
				if calls == 1 {
					return valid, nil
				}
				return tt.process, tt.err
			})
			active := SessionSnapshot{ID: "1", SID: "child", State: SessionActive}
			_, previous, err := CaptureObservationWithTarget(source, active, at)
			if err != nil || previous != target {
				t.Fatalf("initial target = %+v, error = %v, want %+v", previous, err, target)
			}
			observation, gotTarget, err := CaptureObservationWithTarget(source,
				SessionSnapshot{ID: active.ID, SID: active.SID, State: tt.state}, at.Add(time.Second))
			if !errors.Is(err, tt.err) || observation.State != tt.wantState || gotTarget != tt.wantTarget {
				t.Errorf("state = %v, target = %+v, error = %v, want %v, %+v, %v",
					observation.State, gotTarget, err, tt.wantState, tt.wantTarget, tt.err)
			}
			if calls != 1+tt.wantCalls {
				t.Errorf("foreground queries = %d, want %d", calls, 1+tt.wantCalls)
			}
		})
	}
}

func TestWindowTargetMatches(t *testing.T) {
	observed := WindowTarget{Handle: 10, PID: 20, ProcessCreatedAt: 30}
	tests := []struct {
		name     string
		observed WindowTarget
		current  WindowTarget
		want     bool
	}{
		{name: "same foreground window and process", observed: observed, current: observed, want: true},
		{name: "different window in same process", observed: observed, current: WindowTarget{Handle: 11, PID: 20, ProcessCreatedAt: 30}},
		{name: "window gone", observed: observed},
		{name: "window handle reused by another process", observed: observed, current: WindowTarget{Handle: 10, PID: 21, ProcessCreatedAt: 31}},
		{name: "process ID reused", observed: observed, current: WindowTarget{Handle: 10, PID: 20, ProcessCreatedAt: 31}},
		{name: "both targets missing"},
		{name: "window handle missing", observed: WindowTarget{PID: 20, ProcessCreatedAt: 30}, current: WindowTarget{PID: 20, ProcessCreatedAt: 30}},
		{name: "process ID missing", observed: WindowTarget{Handle: 10, ProcessCreatedAt: 30}, current: WindowTarget{Handle: 10, ProcessCreatedAt: 30}},
		{name: "process creation time missing", observed: WindowTarget{Handle: 10, PID: 20}, current: WindowTarget{Handle: 10, PID: 20}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.observed.Matches(tt.current); got != tt.want {
				t.Errorf("Matches(%+v) = %t, want %t", tt.current, got, tt.want)
			}
		})
	}
}
