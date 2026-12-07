package main

import (
	"time"

	"github.com/ebe542/go-screen-time/internal/managedapps"
	"github.com/ebe542/go-screen-time/internal/sessionobserver"
)

func closeBlockedWindow(
	access managedapps.AccessDecision,
	observed sessionobserver.WindowTarget,
	verifyService func() error,
	readForeground func() (sessionobserver.WindowTarget, error),
	requestClose func(uintptr) error,
) error {
	if access != managedapps.AccessBlocked {
		return nil
	}
	if err := verifyService(); err != nil {
		return err
	}

	current, err := readForeground()
	if err != nil {
		return err
	}
	if !observed.Matches(current) {
		return nil
	}

	return requestClose(observed.Handle)
}

type blockedCloseState struct {
	retryAt   time.Time
	modalOpen bool
}

type blockedCloseTracker struct {
	retryDelay time.Duration
	windows    map[sessionobserver.WindowTarget]blockedCloseState
	pending    map[uint32]sessionobserver.WindowTarget
}

func newBlockedCloseTracker(retryDelay time.Duration) *blockedCloseTracker {
	return &blockedCloseTracker{
		retryDelay: retryDelay,
		windows:    make(map[sessionobserver.WindowTarget]blockedCloseState),
		pending:    make(map[uint32]sessionobserver.WindowTarget),
	}
}

func (t *blockedCloseTracker) shouldClose(
	access managedapps.AccessDecision,
	window sessionobserver.WindowTarget,
	modalOpen bool,
	at time.Time,
) bool {
	if access == managedapps.AccessAllowed {
		delete(t.windows, window)
	}
	if access != managedapps.AccessBlocked || !window.Matches(window) {
		return false
	}

	state := t.windows[window]
	if modalOpen {
		state.modalOpen = true
		t.windows[window] = state
		return false
	}
	if state.modalOpen {
		state.modalOpen = false
		state.retryAt = at.Add(t.retryDelay)
		t.windows[window] = state
		return false
	}
	return !at.Before(state.retryAt)
}

func (t *blockedCloseTracker) recordClose(window sessionobserver.WindowTarget, at time.Time) {
	t.windows[window] = blockedCloseState{retryAt: at.Add(t.retryDelay)}
}

func (t *blockedCloseTracker) closeBlockedWindow(
	access managedapps.AccessDecision,
	observed sessionobserver.WindowTarget,
	at time.Time,
	verifyService func() error,
	readForeground func() (sessionobserver.WindowTarget, error),
	inspectWindow func(sessionobserver.WindowTarget) (sessionobserver.WindowTarget, bool, error),
	windowExists func(sessionobserver.WindowTarget) bool,
	requestClose func(uintptr) error,
) error {
	if access == managedapps.AccessAllowed {
		delete(t.windows, observed)
		if t.pending[observed.PID] == observed {
			delete(t.pending, observed.PID)
		}
	}
	if access != managedapps.AccessBlocked {
		return nil
	}

	if err := verifyService(); err != nil {
		return err
	}
	current, err := readForeground()
	if err != nil {
		return err
	}
	if !observed.Matches(current) {
		return nil
	}

	owner, modalOpen, err := inspectWindow(current)
	if err != nil {
		return err
	}
	if pending, ok := t.pending[current.PID]; ok && pending != current {
		if pending.ProcessCreatedAt == current.ProcessCreatedAt && windowExists(pending) {
			// A save window can have no detectable owner. Keep the original close target.
			t.shouldClose(access, pending, true, at)
			return nil
		}
		delete(t.pending, current.PID)
		delete(t.windows, pending)
	}
	if !modalOpen {
		owner = current
	}
	if !t.shouldClose(access, owner, modalOpen, at) {
		return nil
	}
	if err := requestClose(current.Handle); err != nil {
		return err
	}
	t.recordClose(current, at)
	t.pending[current.PID] = current
	return nil
}
