package control

import (
	"maps"
	"slices"
	"sync"
	"time"
)

const (
	parentLoginMaxFailures = 5
	parentLoginLockout     = time.Minute
)

type parentLoginAttempt struct {
	failures    int
	lockedUntil time.Time
}

// ParentLogin limits failed password attempts per parent account.
type ParentLogin struct {
	auth     ParentAuthenticator
	mu       sync.Mutex
	attempts map[string]parentLoginAttempt
}

// NewParentLogin creates a login with independent counters for each parent.
func NewParentLogin(auth ParentAuthenticator) *ParentLogin {
	return &ParentLogin{
		auth:     auth,
		attempts: make(map[string]parentLoginAttempt),
	}
}

// Authenticate checks the account and password at the supplied service time.
func (l *ParentLogin) Authenticate(sid, password string, now time.Time) bool {
	if _, allowed := l.auth.allowedSIDs[sid]; !allowed {
		return false
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	attempt := l.attempts[sid]
	if now.Before(attempt.lockedUntil) {
		return false
	}
	if !attempt.lockedUntil.IsZero() {
		attempt = parentLoginAttempt{}
	}

	if l.auth.Authenticate(sid, password) {
		delete(l.attempts, sid)
		return true
	}

	attempt.failures++
	if attempt.failures == parentLoginMaxFailures {
		attempt.lockedUntil = now.Add(parentLoginLockout)
	}
	l.attempts[sid] = attempt
	return false
}

// AllowedSIDs returns the configured parent accounts in deterministic order.
func (l *ParentLogin) AllowedSIDs() []string {
	return slices.Sorted(maps.Keys(l.auth.allowedSIDs))
}
