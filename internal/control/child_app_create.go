package control

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/ebe542/go-screen-time/internal/managedapps"
	"github.com/ebe542/go-screen-time/internal/policy"
)

type ChildAppRuleCreate struct {
	ChildID          string
	ExpectedRevision string
	App              AppRuleInput
}

type AppRuleInput struct {
	ID              string              `json:"id"`
	ExecutablePaths []string            `json:"executable_paths"`
	Policy          *AppTimePolicyInput `json:"policy"`
	Websites        []WebsiteRuleInput  `json:"websites,omitzero"`
}

type WebsiteRuleInput struct {
	ID       string              `json:"id"`
	Hostname string              `json:"hostname"`
	Policy   *AppTimePolicyInput `json:"policy,omitempty"`
}

type AppTimePolicyInput struct {
	WeekdayWindows  []ChildUsageWindow `json:"weekday_windows"`
	WeekendWindows  []ChildUsageWindow `json:"weekend_windows"`
	AppLimitMinutes *int64             `json:"app_limit_minutes"`
}

func (c AppTimePolicyInput) BuildPolicy(budget policy.DailyBudget) (*policy.AppAccessPolicy, error) {
	weekday, err := buildWindows(c.WeekdayWindows)
	if err != nil {
		return nil, fmt.Errorf("weekday_windows: %w", err)
	}
	weekend, err := buildWindows(c.WeekendWindows)
	if err != nil {
		return nil, fmt.Errorf("weekend_windows: %w", err)
	}

	access := &policy.AppAccessPolicy{
		SharedBudget: budget,
		Schedule: policy.UsageSchedule{
			WeekdayWindows: weekday,
			WeekendWindows: weekend,
		},
	}
	if c.AppLimitMinutes != nil {
		limit, err := policy.MinutesDuration(*c.AppLimitMinutes)
		if err != nil {
			return nil, fmt.Errorf("app_limit_minutes: %w", err)
		}
		access.AppLimit = &policy.AppDailyLimit{Limit: limit}
	}

	return access, nil
}

func buildWindows(configured []ChildUsageWindow) ([]policy.UsageWindow, error) {
	windows := make([]policy.UsageWindow, 0, len(configured))
	for _, window := range configured {
		start, err := parseClockTime(window.Start)
		if err != nil {
			return nil, fmt.Errorf("window start: %w", err)
		}
		end, err := parseClockTime(window.End)
		if err != nil {
			return nil, fmt.Errorf("window end: %w", err)
		}
		allowed, err := policy.NewUsageWindow(start, end)
		if err != nil {
			return nil, err
		}
		windows = append(windows, allowed)
	}
	return windows, nil
}

func parseClockTime(value string) (policy.TimeOfDay, error) {
	if value == "24:00" {
		return policy.NewTimeOfDay(24, 0)
	}
	parsed, err := time.Parse("15:04", value)
	if len(value) != 5 || err != nil {
		return policy.TimeOfDay{}, fmt.Errorf("invalid clock time %q, expected HH:MM", value)
	}
	return policy.NewTimeOfDay(parsed.Hour(), parsed.Minute())
}

// PrepareChildAppRule validates a new app and returns the proposed child profile.
func PrepareChildAppRule(
	registry *managedapps.Registry,
	request ChildAppRuleCreate,
) (managedapps.ChildProfile, error) {
	profile, found := registry.Profile(request.ChildID)
	if !found {
		return managedapps.ChildProfile{}, ErrChildRulesNotFound
	}
	current, err := readChildRules(registry.Profile, request.ChildID)
	if err != nil {
		return managedapps.ChildProfile{}, err
	}
	if request.ExpectedRevision == "" {
		return managedapps.ChildProfile{}, errors.New("expected rule revision is required")
	}
	if request.ExpectedRevision != current.Revision {
		return managedapps.ChildProfile{}, ErrChildRulesConflict
	}
	return appendChildAppRule(profile, request.App)
}

// BuildApp converts a program and its website rules using the child's budget.
func (input AppRuleInput) BuildApp(profile managedapps.ChildProfile) (managedapps.App, error) {
	if len(input.ExecutablePaths) == 0 {
		return managedapps.App{}, errors.New("app requires an executable path")
	}

	app := managedapps.App{
		ID:              input.ID,
		ExecutablePaths: slices.Clone(input.ExecutablePaths),
	}
	if input.Policy != nil {
		if len(input.Websites) > 0 {
			return managedapps.App{}, errors.New("a browser with website rules must be unrestricted")
		}
		if profile.DailyBudget == nil {
			return managedapps.App{}, errors.New("time-limited app requires a daily budget")
		}
		access, err := input.Policy.BuildPolicy(*profile.DailyBudget)
		if err != nil {
			return managedapps.App{}, err
		}
		app.Policy = access
	}

	for _, configured := range input.Websites {
		site := managedapps.Website{
			ID:       configured.ID,
			Hostname: configured.Hostname,
		}
		if configured.Policy != nil {
			if profile.DailyBudget == nil {
				return managedapps.App{}, fmt.Errorf("time-limited website %q requires a daily budget", site.ID)
			}
			access, err := configured.Policy.BuildPolicy(*profile.DailyBudget)
			if err != nil {
				return managedapps.App{}, fmt.Errorf("configure website %q: %w", site.ID, err)
			}
			site.Policy = access
		}
		app.Websites = append(app.Websites, site)
	}
	return app, nil
}

func appendChildAppRule(
	profile managedapps.ChildProfile,
	input AppRuleInput,
) (managedapps.ChildProfile, error) {
	app, err := input.BuildApp(profile)
	if err != nil {
		return managedapps.ChildProfile{}, err
	}

	profile.Apps = append(profile.Apps, app)
	candidate, err := managedapps.NewRegistry([]managedapps.ChildProfile{profile})
	if err != nil {
		return managedapps.ChildProfile{}, err
	}
	result, _ := candidate.Profile(profile.SID)
	return result, nil
}

// LoadStoredChildAppRules applies saved apps to the base registry.
func LoadStoredChildAppRules(
	base *managedapps.Registry,
	stored []policy.StoredAppRule,
) (*managedapps.Registry, error) {
	registry := base
	for _, entry := range stored {
		profile, found := registry.Profile(entry.ChildID)
		if !found {
			return nil, fmt.Errorf("stored app %q has no child profile %q", entry.AppID, entry.ChildID)
		}

		var input AppRuleInput
		if err := json.Unmarshal([]byte(entry.Definition), &input); err != nil {
			return nil, fmt.Errorf("decode stored app %q for child %q: %w", entry.AppID, entry.ChildID, err)
		}
		if input.ID != entry.AppID {
			return nil, fmt.Errorf("stored app ID %q does not match definition ID %q", entry.AppID, input.ID)
		}

		updated, err := appendChildAppRule(profile, input)
		if err != nil {
			return nil, fmt.Errorf("load stored app %q for child %q: %w", entry.AppID, entry.ChildID, err)
		}
		registry, err = registry.WithChildProfile(updated)
		if err != nil {
			return nil, err
		}
	}
	return registry, nil
}
