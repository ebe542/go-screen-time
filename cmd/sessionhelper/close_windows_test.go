package main

import (
	"errors"
	"testing"

	"github.com/ebe542/go-screen-time/internal/managedapps"
	"github.com/ebe542/go-screen-time/internal/sessionobserver"
)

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
