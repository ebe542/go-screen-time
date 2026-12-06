package control

import (
	"errors"
	"time"

	"github.com/ebe542/go-screen-time/internal/managedapps"
	"github.com/ebe542/go-screen-time/internal/usage"
)

// ErrParentLoginRequired indicates that the connection has no parent access.
var ErrParentLoginRequired = errors.New("parent login required")

// ParentSession holds the login state for one connection.
// The connection handler processes requests sequentially.
type ParentSession struct {
	sid           string
	login         *ParentLogin
	reports       ParentUsageReports
	authenticated bool
}

// NewParentSession starts an unauthenticated session for the connection's SID.
func NewParentSession(
	sid string,
	login *ParentLogin,
	readDaily func(string, time.Time) (usage.DailyUsage, error),
) *ParentSession {
	return NewParentSessionWithReports(sid, login, ParentUsageReports{readDaily: readDaily})
}

// NewParentSessionWithReports starts a session with the configured usage readers.
func NewParentSessionWithReports(
	sid string,
	login *ParentLogin,
	reports ParentUsageReports,
) *ParentSession {
	return &ParentSession{
		sid:     sid,
		login:   login,
		reports: reports,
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
	if s.reports.readDaily == nil {
		return usage.DailyUsage{}, errors.New("daily usage reader unavailable")
	}
	return s.reports.readDaily(childID, day)
}

// WeeklyUsage returns the report starting on a date in the policy time zone.
func (s *ParentSession) WeeklyUsage(childID, startDate string) ([]usage.DatedDailyUsage, error) {
	if !s.authenticated {
		return nil, ErrParentLoginRequired
	}
	if s.reports.location == nil || s.reports.readWeekly == nil {
		return nil, errors.New("weekly usage reader unavailable")
	}

	day, err := time.ParseInLocation(time.DateOnly, startDate, s.reports.location)
	if err != nil || day.Format(time.DateOnly) != startDate {
		return nil, errors.New("weekly usage requires a local date in YYYY-MM-DD format")
	}
	return s.reports.readWeekly(childID, day)
}

// UpdateAppLimit changes an app limit after a successful parent login.
func (s *ParentSession) UpdateAppLimit(update AppLimitUpdate) (ChildRules, error) {
	if !s.authenticated {
		return ChildRules{}, ErrParentLoginRequired
	}
	if s.reports.updateAppLimit == nil {
		return ChildRules{}, errors.New("app limit updates unavailable")
	}
	return s.reports.updateAppLimit(update)
}

// ResetAppLimit restores an app's base limit after a successful parent login.
func (s *ParentSession) ResetAppLimit(request AppLimitReset) (ChildRules, error) {
	if !s.authenticated {
		return ChildRules{}, ErrParentLoginRequired
	}
	if s.reports.resetAppLimit == nil {
		return ChildRules{}, errors.New("app limit resets unavailable")
	}
	return s.reports.resetAppLimit(request)
}

// CreateChildAppRule creates an app rule after a successful parent login.
func (s *ParentSession) CreateChildAppRule(request ChildAppRuleCreate) (ChildRules, error) {
	if !s.authenticated {
		return ChildRules{}, ErrParentLoginRequired
	}
	if s.reports.createChildAppRule == nil {
		return ChildRules{}, errors.New("app rule creation unavailable")
	}
	return s.reports.createChildAppRule(request)
}

// ParentUsageReports provides access to recorded usage in the policy time zone.
type ParentUsageReports struct {
	location           *time.Location
	readDaily          func(string, time.Time) (usage.DailyUsage, error)
	readWeekly         func(string, time.Time) ([]usage.DatedDailyUsage, error)
	readProfile        func(string) (managedapps.ChildProfile, bool)
	updateAppLimit     func(AppLimitUpdate) (ChildRules, error)
	resetAppLimit      func(AppLimitReset) (ChildRules, error)
	createChildAppRule func(ChildAppRuleCreate) (ChildRules, error)
	deleteChildAppRule func(ChildAppRuleDelete) (ChildRules, error)
	editChildAppRule   func(ChildAppRuleEdit) (ChildRules, error)
	grantBonus         func(childID, appID string, at time.Time, duration time.Duration) error
}

// NewParentUsageReports configures the readers for parent usage reports.
func NewParentUsageReports(
	location *time.Location,
	readDaily func(string, time.Time) (usage.DailyUsage, error),
	readWeekly func(string, time.Time) ([]usage.DatedDailyUsage, error),
) ParentUsageReports {
	return ParentUsageReports{
		location:   location,
		readDaily:  readDaily,
		readWeekly: readWeekly,
	}
}

// WithChildProfiles adds the active profile reader to the parent operations.
func (r ParentUsageReports) WithChildProfiles(
	read func(string) (managedapps.ChildProfile, bool),
) ParentUsageReports {
	r.readProfile = read
	return r
}

// WithAppLimitUpdates adds the service operation for writing app limits.
func (r ParentUsageReports) WithAppLimitUpdates(
	update func(AppLimitUpdate) (ChildRules, error),
) ParentUsageReports {
	r.updateAppLimit = update
	return r
}

// WithAppLimitResets adds the service operation for resetting app limits.
func (r ParentUsageReports) WithAppLimitResets(
	reset func(AppLimitReset) (ChildRules, error),
) ParentUsageReports {
	r.resetAppLimit = reset
	return r
}

// WithChildAppRuleDeletion adds the service operation for deleting app rules.
func (r ParentUsageReports) WithChildAppRuleDeletion(
	remove func(ChildAppRuleDelete) (ChildRules, error),
) ParentUsageReports {
	r.deleteChildAppRule = remove
	return r
}

// WithBonusGrants adds the service operation for granting bonus time.
func (r ParentUsageReports) WithBonusGrants(
	grant func(string, string, time.Time, time.Duration) error,
) ParentUsageReports {
	r.grantBonus = grant
	return r
}

// DeleteChildAppRule removes a stored app after a successful parent login.
func (s *ParentSession) DeleteChildAppRule(request ChildAppRuleDelete) (ChildRules, error) {
	if !s.authenticated {
		return ChildRules{}, ErrParentLoginRequired
	}
	if s.reports.deleteChildAppRule == nil {
		return ChildRules{}, errors.New("app rule deletion unavailable")
	}
	return s.reports.deleteChildAppRule(request)
}

// WithChildAppRuleCreation adds the service operation for creating app rules.
func (r ParentUsageReports) WithChildAppRuleCreation(
	create func(ChildAppRuleCreate) (ChildRules, error),
) ParentUsageReports {
	r.createChildAppRule = create
	return r
}

// WithChildAppRuleEditing adds the service operation for editing app rules.
func (r ParentUsageReports) WithChildAppRuleEditing(
	edit func(ChildAppRuleEdit) (ChildRules, error),
) ParentUsageReports {
	r.editChildAppRule = edit
	return r
}

// EditChildAppRule edits a stored app after a successful parent login.
func (s *ParentSession) EditChildAppRule(request ChildAppRuleEdit) (ChildRules, error) {
	if !s.authenticated {
		return ChildRules{}, ErrParentLoginRequired
	}
	if s.reports.editChildAppRule == nil {
		return ChildRules{}, errors.New("app rule editing unavailable")
	}
	return s.reports.editChildAppRule(request)
}
