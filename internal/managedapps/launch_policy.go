package managedapps

import (
	"crypto/sha256"
	"encoding/xml"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

type launchPolicyXML struct {
	XMLName     xml.Name              `xml:"AppLockerPolicy"`
	Version     string                `xml:"Version,attr"`
	Collections []launchCollectionXML `xml:"RuleCollection"`
}

type launchCollectionXML struct {
	Type           string                   `xml:"Type,attr"`
	Mode           string                   `xml:"EnforcementMode,attr"`
	Rules          []launchRuleXML          `xml:"FilePathRule,omitempty"`
	PublisherRules []launchPublisherRuleXML `xml:"FilePublisherRule,omitempty"`
}

type launchRuleXML struct {
	ID          string          `xml:"Id,attr"`
	Name        string          `xml:"Name,attr"`
	Description string          `xml:"Description,attr"`
	SID         string          `xml:"UserOrGroupSid,attr"`
	Action      string          `xml:"Action,attr"`
	Conditions  []launchPathXML `xml:"Conditions>FilePathCondition"`
	Exceptions  []launchPathXML `xml:"Exceptions>FilePathCondition,omitempty"`
}

type launchPathXML struct {
	Path string `xml:"Path,attr"`
}

type launchPublisherRuleXML struct {
	ID          string                      `xml:"Id,attr"`
	Name        string                      `xml:"Name,attr"`
	Description string                      `xml:"Description,attr"`
	SID         string                      `xml:"UserOrGroupSid,attr"`
	Action      string                      `xml:"Action,attr"`
	Condition   launchPublisherConditionXML `xml:"Conditions>FilePublisherCondition"`
}

type launchPublisherConditionXML struct {
	Publisher string                `xml:"PublisherName,attr"`
	Product   string                `xml:"ProductName,attr"`
	Binary    string                `xml:"BinaryName,attr"`
	Version   launchVersionRangeXML `xml:"BinaryVersionRange"`
}

type launchVersionRangeXML struct {
	Low  string `xml:"LowSection,attr"`
	High string `xml:"HighSection,attr"`
}

// BuildLaunchPolicyXML builds an audit-only policy from configured apps.
func BuildLaunchPolicyXML(registry *Registry, baseline []string) ([]byte, error) {
	return buildLaunchPolicyXML(registry, baseline, "AuditOnly", nil)
}

// BuildAvailableLaunchPolicyXML includes only apps currently allowed to run.
func BuildAvailableLaunchPolicyXML(
	registry *Registry,
	baseline []string,
	store AccessStore,
	at time.Time,
	breakStartedAt func(string) time.Time,
) ([]byte, error) {
	return buildLaunchPolicyXML(registry, baseline, "AuditOnly", func(sid string, app App) (bool, error) {
		return registry.launchAppAllowed(store, sid, app, at, breakStartedAt(sid))
	})
}

func buildLaunchPolicyXML(
	registry *Registry,
	baseline []string,
	exeMode string,
	allowApp func(sid string, app App) (bool, error),
) ([]byte, error) {
	if registry == nil || len(registry.profiles) == 0 {
		return nil, errors.New("launch policy requires at least one child profile")
	}
	if len(baseline) == 0 {
		return nil, errors.New("launch policy requires a Windows baseline")
	}

	rules := []launchRuleXML{
		{
			ID:          launchRuleID("allow-executables"),
			Name:        "Allow all executables",
			Description: "General executable access",
			SID:         "S-1-1-0",
			Action:      "Allow",
			Conditions:  []launchPathXML{{Path: "*"}},
		},
	}

	for _, sid := range slices.Sorted(maps.Keys(registry.profiles)) {
		paths := slices.Clone(baseline)
		for _, app := range registry.profiles[sid].Apps {
			if len(app.ExecutablePaths) == 0 {
				continue
			}
			if allowApp != nil {
				allowed, err := allowApp(sid, app)
				if err != nil {
					return nil, fmt.Errorf("evaluate launch access for child %q, app %q: %w", sid, app.ID, err)
				}
				if !allowed {
					continue
				}
			}
			paths = append(paths, app.ExecutablePaths...)
		}

		exceptions, err := launchExceptions(paths)
		if err != nil {
			return nil, fmt.Errorf("build launch rule for %q: %w", sid, err)
		}
		rules = append(rules, launchRuleXML{
			ID:          launchRuleID("restrict-child/" + sid),
			Name:        "Restrict managed child",
			Description: "Allow the Windows baseline and approved apps",
			SID:         sid,
			Action:      "Deny",
			Conditions:  []launchPathXML{{Path: "*"}},
			Exceptions:  exceptions,
		})
	}

	document := launchPolicyXML{
		Version: "1",
		Collections: []launchCollectionXML{
			{
				Type:  "Exe",
				Mode:  exeMode,
				Rules: rules,
			},
			{
				Type: "Appx",
				Mode: "AuditOnly",
				PublisherRules: []launchPublisherRuleXML{
					{
						ID:          launchRuleID("allow-signed-packaged-apps"),
						Name:        "Allow signed packaged apps",
						Description: "Keep packaged apps available",
						SID:         "S-1-1-0",
						Action:      "Allow",
						Condition: launchPublisherConditionXML{
							Publisher: "*",
							Product:   "*",
							Binary:    "*",
							Version:   launchVersionRangeXML{Low: "0.0.0.0", High: "*"},
						},
					},
				},
			},
		},
	}
	return xml.MarshalIndent(document, "", "  ")
}

func launchExceptions(paths []string) ([]launchPathXML, error) {
	exceptions := make([]launchPathXML, 0, len(paths))
	seen := make(map[string]bool, len(paths))
	for _, path := range paths {
		path = strings.ReplaceAll(strings.TrimSpace(path), "/", `\`)
		if path == "" || strings.ContainsAny(path, "*?") {
			return nil, fmt.Errorf("invalid launch exception path %q", path)
		}
		key := strings.ToLower(path)
		if !seen[key] {
			exceptions = append(exceptions, launchPathXML{Path: path})
			seen[key] = true
		}
	}
	return exceptions, nil
}

func launchRuleID(scope string) string {
	sum := sha256.Sum256([]byte("go-screen-time/app-locker/" + scope))
	sum[6] = (sum[6] & 0x0f) | 0x80
	sum[8] = (sum[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", sum[:4], sum[4:6], sum[6:8], sum[8:10], sum[10:16])
}

// ResolveLaunchAppPaths resolves approved app IDs for a managed child.
func (r *Registry) ResolveLaunchAppPaths(childSID string, appIDs []string) ([]string, error) {
	profile, ok := r.profiles[childSID]
	if !ok {
		return nil, fmt.Errorf("unknown child SID %q", childSID)
	}

	appsByID := make(map[string]App, len(profile.Apps))
	for _, app := range profile.Apps {
		appsByID[app.ID] = app
	}

	var paths []string
	for _, id := range appIDs {
		app, ok := appsByID[id]
		if !ok {
			return nil, fmt.Errorf("unknown app ID %q for child %q", id, childSID)
		}
		paths = append(paths, app.ExecutablePaths...)
	}

	return paths, nil
}

// ValidateLaunchAppEnrollment checks that an app uses exactly its registered executable paths.
func (r *Registry) ValidateLaunchAppEnrollment(childSID, appID string, executablePaths []string) error {
	registered, err := r.ResolveLaunchAppPaths(childSID, []string{appID})
	if err != nil {
		return err
	}
	if len(registered) == 0 || len(executablePaths) != len(registered) {
		return fmt.Errorf("app %q for child %q requires the complete registered executable path list", appID, childSID)
	}

	remaining := make(map[string]struct{}, len(registered))
	for _, path := range registered {
		key, ok := executableKey(path)
		if !ok {
			return fmt.Errorf("invalid registered executable path %q for app %q", path, appID)
		}
		remaining[key] = struct{}{}
	}

	for _, path := range executablePaths {
		key, ok := executableKey(path)
		if !ok {
			return fmt.Errorf("invalid executable path %q for app %q", path, appID)
		}
		if _, found := remaining[key]; !found {
			return fmt.Errorf("unexpected or repeated executable path %q for app %q", path, appID)
		}
		delete(remaining, key)
	}
	return nil
}

// BuildGrantedLaunchPolicyXML builds an audit policy from a complete set of app grants.
func BuildGrantedLaunchPolicyXML(
	registry *Registry,
	baseline []string,
	grants map[string][]string,
) ([]byte, error) {
	return BuildGrantedLaunchPolicyXMLWithMode(registry, baseline, grants, "AuditOnly")
}

// BuildGrantedLaunchPolicyXMLWithMode sets the executable enforcement mode.
func BuildGrantedLaunchPolicyXMLWithMode(
	registry *Registry,
	baseline []string,
	grants map[string][]string,
	exeMode string,
) ([]byte, error) {
	if exeMode != "AuditOnly" && exeMode != "Enabled" {
		return nil, fmt.Errorf("invalid executable enforcement mode %q", exeMode)
	}
	if registry == nil || len(registry.profiles) == 0 {
		return nil, errors.New("launch policy requires at least one child profile")
	}

	for sid := range registry.profiles {
		if _, ok := grants[sid]; !ok {
			return nil, fmt.Errorf("missing launch grants for child %q", sid)
		}
	}
	for sid, appIDs := range grants {
		if _, err := registry.ResolveLaunchAppPaths(sid, appIDs); err != nil {
			return nil, err
		}
	}

	return buildLaunchPolicyXML(registry, baseline, exeMode, func(sid string, app App) (bool, error) {
		return slices.Contains(grants[sid], app.ID), nil
	})
}

// BuildAvailableLaunchGrants lists the app IDs currently allowed for each child.
func BuildAvailableLaunchGrants(
	registry *Registry,
	store AccessStore,
	at time.Time,
	breakStartedAt func(string) time.Time,
) (map[string][]string, error) {
	return buildAvailableLaunchGrants(registry, store, at, breakStartedAt,
		func(string, App) bool { return true },
	)
}

// BuildMonitoredLaunchGrants limits timed grants to the monitored child.
func BuildMonitoredLaunchGrants(
	registry *Registry,
	store AccessStore,
	at time.Time,
	breakStartedAt func(string) time.Time,
	monitoredChildSID string,
) (map[string][]string, error) {
	return buildAvailableLaunchGrants(registry, store, at, breakStartedAt,
		func(sid string, app App) bool {
			return app.Policy == nil || sid == monitoredChildSID
		},
	)
}

func buildAvailableLaunchGrants(
	registry *Registry,
	store AccessStore,
	at time.Time,
	breakStartedAt func(string) time.Time,
	include func(string, App) bool,
) (map[string][]string, error) {
	if registry == nil || len(registry.profiles) == 0 {
		return nil, errors.New("launch policy requires at least one child profile")
	}

	grants := make(map[string][]string, len(registry.profiles))
	for sid, profile := range registry.profiles {
		appIDs := make([]string, 0, len(profile.Apps))
		for _, app := range profile.Apps {
			if len(app.ExecutablePaths) == 0 || !include(sid, app) {
				continue
			}
			allowed, err := registry.launchAppAllowed(store, sid, app, at, breakStartedAt(sid))
			if err != nil {
				return nil, fmt.Errorf("evaluate launch access for child %q, app %q: %w", sid, app.ID, err)
			}
			if allowed {
				appIDs = append(appIDs, app.ID)
			}
		}
		slices.Sort(appIDs)
		grants[sid] = appIDs
	}
	return grants, nil
}

func (r *Registry) launchAppAllowed(
	store AccessStore,
	sid string,
	app App,
	at time.Time,
	breakStartedAt time.Time,
) (bool, error) {
	decision, err := r.EvaluateAccess(store, sid, app.ExecutablePaths[0], at, breakStartedAt)
	return decision == AccessAllowed, err
}
