package control

import (
	"errors"
	"time"

	"github.com/ebe542/go-screen-time/internal/policy"
)

// ParentBonusGrant requests bonus time for a child's shared budget or one app.
type ParentBonusGrant struct {
	ChildID string
	AppID   string // Empty means the child's shared daily budget.
	Minutes int64
}

// GrantBonus validates and records a local bonus after a successful parent login.
func (s *ParentSession) GrantBonus(request ParentBonusGrant, at time.Time) error {
	if !s.authenticated {
		return ErrParentLoginRequired
	}
	if s.reports.readProfile == nil || s.reports.grantBonus == nil {
		return errors.New("parent bonus grants unavailable")
	}

	profile, found := s.reports.readProfile(request.ChildID)
	if !found {
		return ErrChildRulesNotFound
	}
	duration, err := policy.MinutesDuration(request.Minutes)
	if err != nil || duration == 0 {
		return errors.New("bonus minutes must be a positive duration")
	}

	if request.AppID == "" {
		return s.reports.grantBonus(request.ChildID, "", at, duration)
	}
	for _, app := range profile.Apps {
		if app.ID == request.AppID && app.Policy != nil {
			return s.reports.grantBonus(request.ChildID, request.AppID, at, duration)
		}
	}
	return errors.New("bonus time requires a known time-limited app")
}
