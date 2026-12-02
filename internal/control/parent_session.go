package control

import (
	"errors"
	"time"

	"github.com/ebe542/go-screen-time/internal/usage"
)

// ErrParentLoginRequired indicates that the connection has no parent access.
var ErrParentLoginRequired = errors.New("parent login required")

// ParentSession holds the login state for one connection.
// The connection handler processes requests sequentially.
type ParentSession struct {
	sid           string
	login         *ParentLogin
	readDaily     func(string, time.Time) (usage.DailyUsage, error)
	authenticated bool
}

// NewParentSession starts an unauthenticated session for the connection's SID.
func NewParentSession(
	sid string,
	login *ParentLogin,
	readDaily func(string, time.Time) (usage.DailyUsage, error),
) *ParentSession {
	return &ParentSession{
		sid:       sid,
		login:     login,
		readDaily: readDaily,
	}
}

// Login updates this connection's authentication state.
func (s *ParentSession) Login(password string, now time.Time) bool {
	s.authenticated = s.login != nil && s.login.Authenticate(s.sid, password, now)
	return s.authenticated
}

// DailyUsage returns a child's daily usage after a successful login.
func (s *ParentSession) DailyUsage(childID string, day time.Time) (usage.DailyUsage, error) {
	if !s.authenticated {
		return usage.DailyUsage{}, ErrParentLoginRequired
	}
	if s.readDaily == nil {
		return usage.DailyUsage{}, errors.New("daily usage reader unavailable")
	}
	return s.readDaily(childID, day)
}
