// Package managedapps maps Windows accounts and executables to access policies.
package managedapps

import (
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/ebe542/go-screen-time/internal/policy"
)

// ChildProfile lists the managed apps for a Windows account.
type ChildProfile struct {
	SID         string
	Apps        []App
	BreakRule   policy.BreakRule
	DailyBudget *policy.DailyBudget
}

// App groups executable paths that share a stable ID and an access policy.
type App struct {
	ID              string
	ExecutablePaths []string
	Policy          *policy.AppAccessPolicy
	Websites        []Website `json:",omitempty"`
}

// Website defines access to one exact hostname within a browser.
type Website struct {
	ID       string
	Hostname string
	Policy   *policy.AppAccessPolicy
}

// Assignment identifies the child and app that a policy applies to.
type Assignment struct {
	ChildID string
	AppID   string
	Policy  *policy.AppAccessPolicy
}

// Registry looks up managed apps by Windows account SID and executable path.
type Registry struct {
	bySID      map[string]map[string]Assignment
	breakRules map[string]policy.BreakRule
	profiles   map[string]ChildProfile
}

// NewRegistry builds a registry and rejects ambiguous profile assignments.
func NewRegistry(profiles []ChildProfile) (*Registry, error) {
	registry := &Registry{
		bySID:      make(map[string]map[string]Assignment, len(profiles)),
		breakRules: make(map[string]policy.BreakRule, len(profiles)),
		profiles:   make(map[string]ChildProfile, len(profiles)),
	}

	for _, profile := range profiles {
		if strings.TrimSpace(profile.SID) == "" {
			return nil, fmt.Errorf("child profile requires a Windows account SID")
		}
		if _, exists := registry.bySID[profile.SID]; exists {
			return nil, fmt.Errorf("duplicate child profile for SID %q", profile.SID)
		}

		profile = cloneChildProfile(profile)
		byPath := make(map[string]Assignment)
		appIDs := make(map[string]struct{}, len(profile.Apps))
		for i := range profile.Apps {
			app := &profile.Apps[i]
			if strings.TrimSpace(app.ID) == "" {
				return nil, fmt.Errorf("managed app for SID %q requires an ID", profile.SID)
			}
			if _, exists := appIDs[app.ID]; exists {
				return nil, fmt.Errorf("duplicate app ID %q for SID %q", app.ID, profile.SID)
			}
			appIDs[app.ID] = struct{}{}

			hostnames := make(map[string]struct{}, len(app.Websites))
			for j := range app.Websites {
				site := &app.Websites[j]
				if strings.TrimSpace(site.ID) == "" {
					return nil, fmt.Errorf("website for app %q requires an ID", app.ID)
				}
				if _, exists := appIDs[site.ID]; exists {
					return nil, fmt.Errorf("duplicate rule ID %q for SID %q", site.ID, profile.SID)
				}
				appIDs[site.ID] = struct{}{}

				if !validWebsiteHostname(site.Hostname) {
					return nil, fmt.Errorf("invalid hostname %q for app %q", site.Hostname, app.ID)
				}
				hostname := strings.ToLower(site.Hostname)
				if _, exists := hostnames[hostname]; exists {
					return nil, fmt.Errorf("duplicate hostname %q for app %q", site.Hostname, app.ID)
				}
				hostnames[hostname] = struct{}{}

				if site.Policy != nil {
					site.Policy.BreakRule = profile.BreakRule
				}
			}
			assignment := Assignment{
				ChildID: profile.SID,
				AppID:   app.ID,
			}
			if app.Policy != nil {
				app.Policy.BreakRule = profile.BreakRule
				assignment.Policy = app.Policy
			}
			for _, executable := range app.ExecutablePaths {
				key, ok := executableKey(executable)
				if !ok {
					return nil, fmt.Errorf("app %q requires an absolute drive path, got %q",
						app.ID, executable)
				}
				if previous, exists := byPath[key]; exists && previous.AppID != app.ID {
					return nil, fmt.Errorf("path %q is assigned to apps %q and %q for SID %q",
						executable, previous.AppID, app.ID, profile.SID)
				}
				byPath[key] = assignment
			}
		}
		registry.bySID[profile.SID] = byPath
		registry.breakRules[profile.SID] = profile.BreakRule
		registry.profiles[profile.SID] = profile
	}

	return registry, nil
}

// Match finds the policy for an executable running under the given account.
func (r *Registry) Match(sid, executable string) (Assignment, bool) {
	key, ok := executableKey(executable)
	if !ok {
		return Assignment{}, false
	}
	assignment, found := r.bySID[sid][key]
	return assignment, found
}

func executableKey(executable string) (string, bool) {
	executable = strings.ToUpper(strings.ReplaceAll(executable, `\`, "/"))
	if len(executable) < 4 || executable[0] < 'A' || executable[0] > 'Z' ||
		executable[1] != ':' || executable[2] != '/' {
		return "", false
	}

	cleaned := path.Clean(executable[2:])
	if cleaned == "/" {
		return "", false
	}
	return executable[:2] + cleaned, true
}

var hostnameLabel = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)

func validWebsiteHostname(hostname string) bool {
	if len(hostname) > 253 {
		return false
	}
	for _, label := range strings.Split(hostname, ".") {
		if !hostnameLabel.MatchString(label) {
			return false
		}
	}
	return true
}

// BreakRules returns a copy of the configured child break rules.
func (r *Registry) BreakRules() map[string]policy.BreakRule {
	return maps.Clone(r.breakRules)
}

// ChildSIDs returns the managed account SIDs in sorted order.
func (r *Registry) ChildSIDs() []string {
	return slices.Sorted(maps.Keys(r.profiles))
}

// Profile returns a copy of the active rules for the given child SID.
func (r *Registry) Profile(sid string) (ChildProfile, bool) {
	profile, found := r.profiles[sid]
	if !found {
		return ChildProfile{}, false
	}
	return cloneChildProfile(profile), true
}

// WithAppLimitOverrides builds a registry with the applicable saved app limits.
func (r *Registry) WithAppLimitOverrides(overrides []policy.AppLimitOverride) (*Registry, error) {
	if len(overrides) == 0 {
		return r, nil
	}

	type appKey struct {
		childID string
		appID   string
	}
	limits := make(map[appKey]policy.AppDailyLimit, len(overrides))
	for _, override := range overrides {
		limits[appKey{childID: override.ChildID, appID: override.AppID}] =
			policy.AppDailyLimit{Limit: override.Limit}
	}

	profiles := make([]ChildProfile, 0, len(r.profiles))
	for _, saved := range r.profiles {
		profile := cloneChildProfile(saved)
		for i := range profile.Apps {
			app := &profile.Apps[i]
			limit, found := limits[appKey{childID: profile.SID, appID: app.ID}]
			if !found || app.Policy == nil {
				continue
			}
			if limit.Limit < 0 {
				return nil, fmt.Errorf("negative limit override for child %q and app %q", profile.SID, app.ID)
			}
			app.Policy.AppLimit = &limit
		}
		profiles = append(profiles, profile)
	}
	return NewRegistry(profiles)
}

// WithChildProfile replaces one existing profile and rebuilds the registry.
func (r *Registry) WithChildProfile(profile ChildProfile) (*Registry, error) {
	if _, found := r.profiles[profile.SID]; !found {
		return nil, fmt.Errorf("unknown child profile %q", profile.SID)
	}

	profiles := make([]ChildProfile, 0, len(r.profiles))
	for sid, existing := range r.profiles {
		if sid == profile.SID {
			existing = profile
		}
		profiles = append(profiles, existing)
	}
	return NewRegistry(profiles)
}

func cloneChildProfile(profile ChildProfile) ChildProfile {
	if profile.DailyBudget != nil {
		budget := *profile.DailyBudget
		profile.DailyBudget = &budget
	}

	profile.Apps = slices.Clone(profile.Apps)
	for i := range profile.Apps {
		app := &profile.Apps[i]
		app.ExecutablePaths = slices.Clone(app.ExecutablePaths)
		app.Policy = cloneAccessPolicy(app.Policy)
		app.Websites = slices.Clone(app.Websites)
		for j := range app.Websites {
			site := &app.Websites[j]
			site.Policy = cloneAccessPolicy(site.Policy)
		}
	}
	return profile
}

func cloneAccessPolicy(source *policy.AppAccessPolicy) *policy.AppAccessPolicy {
	if source == nil {
		return nil
	}

	access := *source
	access.Schedule.WeekdayWindows = slices.Clone(access.Schedule.WeekdayWindows)
	access.Schedule.WeekendWindows = slices.Clone(access.Schedule.WeekendWindows)
	if access.AppLimit != nil {
		limit := *access.AppLimit
		access.AppLimit = &limit
	}
	return &access
}
