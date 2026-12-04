package control

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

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
	ID              string          `json:"id"`
	ExecutablePaths []string        `json:"executable_paths"`
	Policy          *ChildAppPolicy `json:"policy,omitempty"`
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

// ChildRules returns active rules after a successful parent login.
func (s *ParentSession) ChildRules(childID string) (ChildRules, error) {
	if !s.authenticated {
		return ChildRules{}, ErrParentLoginRequired
	}
	if s.reports.readProfile == nil {
		return ChildRules{}, errors.New("child profile reader unavailable")
	}
	profile, found := s.reports.readProfile(childID)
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
		entry := ChildAppRule{ID: app.ID, ExecutablePaths: app.ExecutablePaths}
		if access := app.Policy; access != nil {
			entry.Policy = &ChildAppPolicy{
				SharedBudget: ChildSharedBudget{
					WeekdayMinutes: int64(access.SharedBudget.WeekdayLimit / time.Minute),
					WeekendMinutes: int64(access.SharedBudget.WeekendLimit / time.Minute),
				},
				WeekdayWindows: convertChildWindows(access.Schedule.WeekdayWindows),
				WeekendWindows: convertChildWindows(access.Schedule.WeekendWindows),
			}
			if access.AppLimit != nil {
				minutes := int64(access.AppLimit.Limit / time.Minute)
				entry.Policy.AppLimitMinutes = &minutes
			}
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

func convertChildWindows(windows []policy.UsageWindow) []ChildUsageWindow {
	result := make([]ChildUsageWindow, 0, len(windows))
	for _, window := range windows {
		start, end := window.ClockBounds()
		result = append(result, ChildUsageWindow{Start: start, End: end})
	}
	return result
}
