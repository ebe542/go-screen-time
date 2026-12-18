package control

import (
	"fmt"

	"github.com/ebe542/go-screen-time/internal/managedapps"
	"github.com/ebe542/go-screen-time/internal/policy"
)

// PrepareRuleMigration reconstructs the active rules and verifies broker enrollment.
func PrepareRuleMigration(
	base, broker *managedapps.Registry,
	stored []policy.StoredAppRule,
	overrides []policy.AppLimitOverride,
) (*managedapps.Registry, error) {
	if base == nil || broker == nil {
		return nil, fmt.Errorf("rule migration requires the observer and broker registries")
	}

	withStored, err := LoadStoredChildAppRules(base, stored)
	if err != nil {
		return nil, fmt.Errorf("load saved app rules for migration: %w", err)
	}
	active, err := withStored.WithAppLimitOverrides(overrides)
	if err != nil {
		return nil, fmt.Errorf("apply saved app limits for migration: %w", err)
	}

	for _, sid := range active.ChildSIDs() {
		if _, ok := broker.Profile(sid); !ok {
			return nil, fmt.Errorf("rule migration: child %q is missing from the broker", sid)
		}
		profile, _ := active.Profile(sid)
		for _, app := range profile.Apps {
			if err := broker.ValidateLaunchAppEnrollment(sid, app.ID, app.ExecutablePaths); err != nil {
				brokerPaths, _ := broker.ResolveLaunchAppPaths(sid, []string{app.ID})
				return nil, fmt.Errorf(
					"rule migration: child %q, app %q, observer paths %q, broker paths %q: %w",
					sid, app.ID, app.ExecutablePaths, brokerPaths, err,
				)
			}
		}
	}
	for _, sid := range broker.ChildSIDs() {
		if _, ok := active.Profile(sid); !ok {
			return nil, fmt.Errorf("rule migration: broker child %q has no observer profile", sid)
		}
	}

	return active, nil
}
