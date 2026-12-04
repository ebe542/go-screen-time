package control

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ebe542/go-screen-time/internal/managedapps"
	"github.com/ebe542/go-screen-time/internal/policy"
)

// ActiveChildRules owns the current registry and serializes app limit updates.
type ActiveChildRules struct {
	mu       sync.Mutex
	registry atomic.Pointer[managedapps.Registry]
	save     func(string, string, time.Duration) error
}

// NewActiveChildRules starts with the registry loaded by the service.
func NewActiveChildRules(
	registry *managedapps.Registry,
	save func(string, string, time.Duration) error,
) *ActiveChildRules {
	rules := &ActiveChildRules{save: save}
	rules.registry.Store(registry)
	return rules
}

// Registry returns the current registry snapshot.
func (r *ActiveChildRules) Registry() *managedapps.Registry {
	return r.registry.Load()
}

// ChildRules returns active rules for internal service use.
func (r *ActiveChildRules) ChildRules(childID string) (ChildRules, error) {
	return readChildRules(r.Registry().Profile, childID)
}

// UpdateAppLimit saves and publishes an app limit if the revision is current.
func (r *ActiveChildRules) UpdateAppLimit(update AppLimitUpdate) (ChildRules, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.save == nil {
		return ChildRules{}, errors.New("app limit storage unavailable")
	}
	current := r.Registry()
	rules, err := readChildRules(current.Profile, update.ChildID)
	if err != nil {
		return ChildRules{}, err
	}
	limit, err := ValidateAppLimitUpdate(rules, update)
	if err != nil {
		return ChildRules{}, err
	}

	next, err := current.WithAppLimitOverrides([]policy.AppLimitOverride{{
		ChildID: update.ChildID,
		AppID:   update.AppID,
		Limit:   limit,
	}})
	if err != nil {
		return ChildRules{}, err
	}
	updated, err := readChildRules(next.Profile, update.ChildID)
	if err != nil {
		return ChildRules{}, err
	}

	if err := r.save(update.ChildID, update.AppID, limit); err != nil {
		return ChildRules{}, fmt.Errorf("save app limit: %w", err)
	}
	r.registry.Store(next)
	return updated, nil
}
