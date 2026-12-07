package main

import (
	"errors"
	"testing"
	"time"

	"github.com/ebe542/go-screen-time/internal/managedapps"
	"github.com/ebe542/go-screen-time/internal/sessionobserver"
)

func TestBlockedWindowRetriesAfterSaveDialogCloses(t *testing.T) {
	const retryDelay = 10 * time.Second
	start := time.Unix(100, 0)
	writer := sessionobserver.WindowTarget{Handle: 10, PID: 20, ProcessCreatedAt: 30}
	reopened := sessionobserver.WindowTarget{Handle: 11, PID: 20, ProcessCreatedAt: 30}
	tracker := newBlockedCloseTracker(retryDelay)
	for _, step := range []struct {
		name   string
		after  time.Duration
		window sessionobserver.WindowTarget
		modal  bool
		access managedapps.AccessDecision
		close  bool
	}{
		{"first attempt", 0, writer, false, managedapps.AccessBlocked, true},
		{"repeated observation", time.Second, writer, false, managedapps.AccessBlocked, false},
		{"save dialog stays open", 20 * time.Second, writer, true, managedapps.AccessBlocked, false},
		{"dialog still open", 35 * time.Second, writer, true, managedapps.AccessBlocked, false},
		{"cancel returns to Writer", 36 * time.Second, writer, false, managedapps.AccessBlocked, false},
		{"wait after cancellation", 36*time.Second + retryDelay - time.Second, writer, false, managedapps.AccessBlocked, false},
		{"retry after cancellation", 36*time.Second + retryDelay, writer, false, managedapps.AccessBlocked, true},
		{"new window in the same process", 47 * time.Second, reopened, false, managedapps.AccessBlocked, true},
		{"bonus allows window", 48 * time.Second, reopened, false, managedapps.AccessAllowed, false},
		{"bonus runs out", 49 * time.Second, reopened, false, managedapps.AccessBlocked, true},
		{"retry when original window stays in foreground", 49*time.Second + retryDelay, reopened, false, managedapps.AccessBlocked, true},
	} {
		at := start.Add(step.after)
		got := tracker.shouldClose(step.access, step.window, step.modal, at)
		if got != step.close {
			t.Errorf("%s: close = %t, want %t", step.name, got, step.close)
		}
		if got {
			tracker.recordClose(step.window, at)
		}
	}
}

func TestTrackedClosePreservesOwnedDialogAndChecksForeground(t *testing.T) {
	const retryDelay = 10 * time.Second
	start := time.Unix(100, 0)
	writer := sessionobserver.WindowTarget{Handle: 10, PID: 20, ProcessCreatedAt: 30}
	dialog := sessionobserver.WindowTarget{Handle: 11, PID: 20, ProcessCreatedAt: 30}
	otherWindow := sessionobserver.WindowTarget{Handle: 12, PID: 20, ProcessCreatedAt: 30}
	unverified := errors.New("unverified service")
	tracker := newBlockedCloseTracker(retryDelay)
	for _, step := range []struct {
		name                     string
		after                    time.Duration
		observed, current, owner sessionobserver.WindowTarget
		modal                    bool
		originalClosed           bool
		verifyErr                error
		wantCalls                string
		wantClose                uintptr
	}{
		{name: "first close", observed: writer, current: writer, owner: writer, wantCalls: "verify read inspect close ", wantClose: writer.Handle},
		{name: "owned save dialog", after: 12 * time.Second, observed: dialog, current: dialog, owner: writer, modal: true, wantCalls: "verify read inspect exists "},
		{name: "unrecognized window while original is open", after: 13 * time.Second, observed: otherWindow, current: otherWindow, owner: otherWindow, wantCalls: "verify read inspect exists "},
		{name: "save dialog still open", after: 20 * time.Second, observed: dialog, current: dialog, owner: writer, modal: true, wantCalls: "verify read inspect exists "},
		{name: "cancel returns to owner", after: 21 * time.Second, observed: writer, current: writer, owner: writer, wantCalls: "verify read inspect "},
		{name: "service no longer verified", after: 26 * time.Second, observed: writer, verifyErr: unverified, wantCalls: "verify "},
		{name: "foreground moved before inspection", after: 27 * time.Second, observed: writer, current: otherWindow, wantCalls: "verify read "},
		{name: "wait on verified foreground", after: 30 * time.Second, observed: writer, current: writer, owner: writer, wantCalls: "verify read inspect "},
		{name: "retry original window", after: 31 * time.Second, observed: writer, current: writer, owner: writer, wantCalls: "verify read inspect close ", wantClose: writer.Handle},
		{name: "new window after original closed", after: 32 * time.Second, observed: otherWindow, current: otherWindow, owner: otherWindow, originalClosed: true, wantCalls: "verify read inspect exists close ", wantClose: otherWindow.Handle},
	} {
		var calls string
		var closed uintptr
		err := tracker.closeBlockedWindow(managedapps.AccessBlocked, step.observed, start.Add(step.after),
			func() error { calls += "verify "; return step.verifyErr },
			func() (sessionobserver.WindowTarget, error) { calls += "read "; return step.current, nil },
			func(target sessionobserver.WindowTarget) (sessionobserver.WindowTarget, bool, error) {
				calls += "inspect "
				if target != step.current {
					t.Errorf("%s: inspected target = %+v, want %+v", step.name, target, step.current)
				}
				return step.owner, step.modal, nil
			},
			func(target sessionobserver.WindowTarget) bool {
				calls += "exists "
				if target != writer {
					t.Errorf("%s: checked window = %+v, want %+v", step.name, target, writer)
				}
				return !step.originalClosed
			},
			func(handle uintptr) error { calls += "close "; closed = handle; return nil },
		)
		if !errors.Is(err, step.verifyErr) || calls != step.wantCalls || closed != step.wantClose {
			t.Errorf("%s: error = %v, calls = %q, close = %d, want %v, %q, %d",
				step.name, err, calls, closed, step.verifyErr, step.wantCalls, step.wantClose)
		}
	}
}

func TestCloseBlockedWindow(t *testing.T) {
	observed := sessionobserver.WindowTarget{Handle: 10, PID: 20, ProcessCreatedAt: 30}
	failure := errors.New("Windows query or close failed")
	tests := []struct {
		name      string
		access    managedapps.AccessDecision
		current   sessionobserver.WindowTarget
		verifyErr error
		readErr   error
		closeErr  error
		wantCalls string
		wantErr   error
	}{
		{name: "allowed", access: managedapps.AccessAllowed, current: observed},
		{name: "blocked and matched", access: managedapps.AccessBlocked, current: observed, wantCalls: "verify read close "},
		{name: "unverified service", access: managedapps.AccessBlocked, current: observed, verifyErr: failure, wantCalls: "verify ", wantErr: failure},
		{name: "foreground changed", access: managedapps.AccessBlocked, current: sessionobserver.WindowTarget{Handle: 11, PID: 20, ProcessCreatedAt: 30}, wantCalls: "verify read "},
		{name: "window gone", access: managedapps.AccessBlocked, wantCalls: "verify read "},
		{name: "PID reused", access: managedapps.AccessBlocked, current: sessionobserver.WindowTarget{Handle: 10, PID: 20, ProcessCreatedAt: 31}, wantCalls: "verify read "},
		{name: "read failure", access: managedapps.AccessBlocked, current: observed, readErr: failure, wantCalls: "verify read ", wantErr: failure},
		{name: "close failure", access: managedapps.AccessBlocked, current: observed, closeErr: failure, wantCalls: "verify read close ", wantErr: failure},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var calls string
			err := closeBlockedWindow(tt.access, observed,
				func() error { calls += "verify "; return tt.verifyErr },
				func() (sessionobserver.WindowTarget, error) { calls += "read "; return tt.current, tt.readErr },
				func(handle uintptr) error {
					calls += "close "
					if handle != observed.Handle {
						t.Errorf("close handle = %d, want %d", handle, observed.Handle)
					}
					return tt.closeErr
				},
			)
			if calls != tt.wantCalls || !errors.Is(err, tt.wantErr) {
				t.Errorf("calls = %q, error = %v, want %q and %v", calls, err, tt.wantCalls, tt.wantErr)
			}
		})
	}
}
