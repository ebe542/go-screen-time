// Package control coordinates usage accounting and app access decisions.
package control

import (
	"fmt"
	"time"

	"github.com/ebe542/go-screen-time/internal/managedapps"
	"github.com/ebe542/go-screen-time/internal/tracking"
	"github.com/ebe542/go-screen-time/internal/usage"
)

// Store provides the operations needed to record usage and evaluate access.
type Store interface {
	tracking.BreakStateStore
	managedapps.AccessStore
	WarningSnapshot(childID, appID string, at time.Time) (usage.WarningSnapshot, error)
}

// Controller processes an ordered stream of session observations.
type Controller struct {
	activeRules *ActiveChildRules
	store       Store
	tracker     *tracking.Tracker
	lastAt      time.Time
	warnings    WarningTracker
}

// NewController creates a controller and restores configured break states.
func NewController(
	registry *managedapps.Registry,
	store Store,
	maxGap time.Duration,
) (*Controller, error) {
	return NewControllerWithActiveRules(NewActiveChildRules(registry, nil), store, maxGap)
}

func NewControllerWithActiveRules(activeRules *ActiveChildRules, store Store, maxGap time.Duration) (*Controller, error) {
	registry := activeRules.Registry()
	tracker := tracking.NewPersistentTracker(registry, store, maxGap)
	for childID, rule := range registry.BreakRules() {
		tracker.SetBreakRule(childID, rule)
		if err := tracker.RestoreBreakState(childID); err != nil {
			return nil, fmt.Errorf("restore break state for child %q: %w", childID, err)
		}
	}

	return &Controller{activeRules: activeRules, store: store, tracker: tracker}, nil
}

// Process records the preceding interval and evaluates the current app.
// Observations without a foreground app produce no access decision.
func (c *Controller) Process(observation tracking.Observation) (managedapps.AccessDecision, error) {
	return c.process(observation, c.activeRules.Registry())
}

func (c *Controller) process(observation tracking.Observation, registry *managedapps.Registry) (managedapps.AccessDecision, error) {
	if observation.At.Before(c.lastAt) {
		return "", nil
	}
	if err := c.tracker.ObserveWithRegistry(observation, registry); err != nil {
		return "", err
	}
	c.lastAt = observation.At

	if observation.State != tracking.ObservationForeground {
		return "", nil
	}

	state := c.tracker.BreakState(observation.SID)
	return registry.EvaluateAccess(
		c.store,
		observation.SID,
		observation.ExecutablePath,
		observation.At,
		state.StartedAt,
	)
}

// Decision contains the current access result and an optional advance warning.
type Decision struct {
	Access  managedapps.AccessDecision
	Warning *Warning
}

// ProcessWithWarning processes the observation and predicts upcoming limits
// for an allowed, time-limited app.
func (c *Controller) ProcessWithWarning(observation tracking.Observation) (Decision, error) {
	registry := c.activeRules.Registry()
	access, err := c.process(observation, registry)
	result := Decision{Access: access}
	if err != nil || access != managedapps.AccessAllowed {
		return result, err
	}

	assignment, found := registry.Match(observation.SID, observation.ExecutablePath)
	if !found || assignment.Policy == nil {
		return result, nil
	}

	snapshot, err := c.store.WarningSnapshot(
		assignment.ChildID, assignment.AppID, observation.At,
	)
	if err != nil {
		return result, fmt.Errorf("read usage for advance warning: %w", err)
	}

	stops := PredictStops(
		snapshot.At,
		assignment.AppID,
		*assignment.Policy,
		snapshot.Used,
		snapshot.Bonuses,
		c.tracker.BreakState(assignment.ChildID),
	)
	warning, found := c.warnings.Update(WarningTarget{
		ChildID: assignment.ChildID,
		AppID:   assignment.AppID,
	}, snapshot.At, stops)
	if found {
		result.Warning = &warning
	}
	return result, nil
}

// BuildLaunchPolicyXML builds the current launch policy without booking usage.
func (c *Controller) BuildLaunchPolicyXML(baseline []string, at time.Time) ([]byte, error) {
	return managedapps.BuildAvailableLaunchPolicyXML(
		c.activeRules.Registry(),
		baseline,
		c.store,
		at,
		func(childID string) time.Time {
			return c.tracker.BreakState(childID).StartedAt
		},
	)
}

// BuildLaunchGrants returns the app IDs currently allowed for each managed child.
func (c *Controller) BuildLaunchGrants(at time.Time) (map[string][]string, error) {
	return managedapps.BuildAvailableLaunchGrants(
		c.activeRules.Registry(),
		c.store,
		at,
		func(childID string) time.Time {
			return c.tracker.BreakState(childID).StartedAt
		},
	)
}

// BuildMonitoredLaunchGrants limits timed grants to the monitored child.
func (c *Controller) BuildMonitoredLaunchGrants(
	at time.Time,
	monitoredChildSID string,
) (map[string][]string, error) {
	return c.buildMonitoredLaunchGrants(c.activeRules.Registry(), at, monitoredChildSID)
}

// LaunchGrantSnapshot pairs app grants with the child rule revisions used to calculate them.
type LaunchGrantSnapshot struct {
	Grants    map[string][]string `json:"grants"`
	Revisions map[string]string   `json:"revisions,omitempty"`
}

// BuildMonitoredLaunchGrantSnapshot computes grants and revisions from one active registry.
func (c *Controller) BuildMonitoredLaunchGrantSnapshot(at time.Time, monitoredChildSID string) (LaunchGrantSnapshot, error) {
	registry := c.activeRules.Registry()
	grants, err := c.buildMonitoredLaunchGrants(registry, at, monitoredChildSID)
	if err != nil {
		return LaunchGrantSnapshot{}, err
	}
	revisions := make(map[string]string, len(grants))
	for childID := range grants {
		rules, err := readChildRules(registry.Profile, childID)
		if err != nil {
			return LaunchGrantSnapshot{}, err
		}
		revisions[childID] = rules.Revision
	}
	return LaunchGrantSnapshot{Grants: grants, Revisions: revisions}, nil
}

func (c *Controller) buildMonitoredLaunchGrants(
	registry *managedapps.Registry,
	at time.Time,
	monitoredChildSID string,
) (map[string][]string, error) {
	return managedapps.BuildMonitoredLaunchGrants(
		registry,
		c.store,
		at,
		func(childID string) time.Time {
			return c.tracker.BreakState(childID).StartedAt
		},
		monitoredChildSID,
	)
}
