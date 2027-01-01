package control

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/ebe542/go-screen-time/internal/managedapps"
	"github.com/ebe542/go-screen-time/internal/policy"
)

// ErrChildRulesNotFound indicates that the child has no active profile.
var ErrChildRulesNotFound = errors.New("child rules not found")

// ChildRules describes the active rules of a child account.
type ChildRules struct {
	ChildID  string         `json:"child_id"`
	Break    *ChildBreak    `json:"break,omitempty"`
	Apps     []ChildAppRule `json:"apps"`
	Revision string         `json:"revision,omitempty"`
}

type ChildBreak struct {
	AfterMinutes    int64 `json:"after_minutes"`
	DurationMinutes int64 `json:"duration_minutes"`
}

type ChildAppRule struct {
	ID              string             `json:"id"`
	ExecutablePaths []string           `json:"executable_paths"`
	Policy          *ChildAppPolicy    `json:"policy,omitempty"`
	Websites        []ChildWebsiteRule `json:"websites,omitempty"`
}

type ChildWebsiteRule struct {
	ID       string          `json:"id"`
	Hostname string          `json:"hostname"`
	Policy   *ChildAppPolicy `json:"policy,omitempty"`
}

type ChildAppPolicy struct {
	SharedBudget    ChildSharedBudget  `json:"shared_budget"`
	WeekdayWindows  []ChildUsageWindow `json:"weekday_windows"`
	WeekendWindows  []ChildUsageWindow `json:"weekend_windows"`
	AppLimitMinutes *int64             `json:"app_limit_minutes,omitempty"`
}

type ChildSharedBudget struct {
	WeekdayMinutes int64 `json:"weekday_minutes"`
	WeekendMinutes int64 `json:"weekend_minutes"`
}

type ChildUsageWindow struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

// ErrChildRulesConflict indicates that the client's rule revision is stale.
var ErrChildRulesConflict = errors.New("child rules have changed")

// AppLimitUpdate requests a new daily limit for one time-limited app.
type AppLimitUpdate struct {
	ChildID          string
	AppID            string
	LimitMinutes     int64
	ExpectedRevision string
}

// ValidateAppLimitUpdate validates an update against the current child rules.
func ValidateAppLimitUpdate(current ChildRules, update AppLimitUpdate) (time.Duration, error) {
	if strings.TrimSpace(update.ChildID) == "" || update.ChildID != current.ChildID {
		return 0, ErrChildRulesNotFound
	}
	if strings.TrimSpace(update.AppID) == "" {
		return 0, errors.New("app ID is required")
	}
	if strings.TrimSpace(update.ExpectedRevision) == "" {
		return 0, errors.New("expected rule revision is required")
	}
	if update.ExpectedRevision != current.Revision {
		return 0, ErrChildRulesConflict
	}

	const maxMinutes = (1<<63 - 1) / int64(time.Minute)
	if update.LimitMinutes < 0 || update.LimitMinutes > maxMinutes {
		return 0, errors.New("app limit minutes out of range")
	}

	for _, app := range current.Apps {
		if app.ID != update.AppID {
			continue
		}
		if app.Policy == nil {
			return 0, errors.New("app has no time policy")
		}
		return time.Duration(update.LimitMinutes) * time.Minute, nil
	}
	return 0, errors.New("app not found in child rules")
}

// ChildRules returns active rules after a successful parent login.
func (s *ParentSession) ChildRules(childID string) (ChildRules, error) {
	if !s.authenticated {
		return ChildRules{}, ErrParentLoginRequired
	}

	return readChildRules(s.reports.readProfile, childID)
}

func readChildRules(
	readProfile func(string) (managedapps.ChildProfile, bool),
	childID string,
) (ChildRules, error) {
	if readProfile == nil {
		return ChildRules{}, errors.New("child profile reader unavailable")
	}
	profile, found := readProfile(childID)
	if !found {
		return ChildRules{}, ErrChildRulesNotFound
	}

	result := ChildRules{ChildID: profile.SID, Apps: make([]ChildAppRule, 0, len(profile.Apps))}
	if rule := profile.BreakRule; rule.After > 0 && rule.Duration > 0 {
		result.Break = &ChildBreak{
			AfterMinutes:    int64(rule.After / time.Minute),
			DurationMinutes: int64(rule.Duration / time.Minute),
		}
	}
	for _, app := range profile.Apps {
		entry := ChildAppRule{
			ID:              app.ID,
			ExecutablePaths: app.ExecutablePaths,
			Policy:          childAppPolicy(app.Policy),
		}
		for _, site := range app.Websites {
			entry.Websites = append(entry.Websites, ChildWebsiteRule{
				ID:       site.ID,
				Hostname: site.Hostname,
				Policy:   childAppPolicy(site.Policy),
			})
		}
		result.Apps = append(result.Apps, entry)
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		return ChildRules{}, err
	}
	revision := sha256.Sum256(encoded)
	result.Revision = hex.EncodeToString(revision[:])
	return result, nil
}

func childAppPolicy(access *policy.AppAccessPolicy) *ChildAppPolicy {
	if access == nil {
		return nil
	}
	result := &ChildAppPolicy{
		SharedBudget: ChildSharedBudget{
			WeekdayMinutes: int64(access.SharedBudget.WeekdayLimit / time.Minute),
			WeekendMinutes: int64(access.SharedBudget.WeekendLimit / time.Minute),
		},
		WeekdayWindows: convertChildWindows(access.Schedule.WeekdayWindows),
		WeekendWindows: convertChildWindows(access.Schedule.WeekendWindows),
	}
	if access.AppLimit != nil {
		minutes := int64(access.AppLimit.Limit / time.Minute)
		result.AppLimitMinutes = &minutes
	}
	return result
}

func convertChildWindows(windows []policy.UsageWindow) []ChildUsageWindow {
	result := make([]ChildUsageWindow, 0, len(windows))
	for _, window := range windows {
		start, end := window.ClockBounds()
		result = append(result, ChildUsageWindow{Start: start, End: end})
	}
	return result
}
