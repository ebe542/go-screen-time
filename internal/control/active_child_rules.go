package control

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ebe542/go-screen-time/internal/managedapps"
	"github.com/ebe542/go-screen-time/internal/policy"
)

type appLimitKey struct {
	childID string
	appID   string
}

// AppLimitReset requests that one app return to its configured base limit.
type AppLimitReset struct {
	ChildID          string
	AppID            string
	ExpectedRevision string
}

// ActiveChildRules owns the current registry and serializes app limit updates.
type ActiveChildRules struct {
	mu         sync.Mutex
	registry   atomic.Pointer[managedapps.Registry]
	save       func(string, string, time.Duration) error
	base       *managedapps.Registry
	overrides  map[appLimitKey]policy.AppLimitOverride
	delete     func(string, string) error
	storedApps map[appLimitKey]struct{}
}

// ChildAppRuleDelete requests removal of an app added through the parent interface.
type ChildAppRuleDelete struct {
	ChildID          string
	AppID            string
	ExpectedRevision string
}

// NewActiveChildRules starts with the registry loaded by the service.
func NewActiveChildRules(
	registry *managedapps.Registry,
	save func(string, string, time.Duration) error,
) *ActiveChildRules {
	rules := &ActiveChildRules{
		save:       save,
		base:       registry,
		overrides:  make(map[appLimitKey]policy.AppLimitOverride),
		storedApps: make(map[appLimitKey]struct{}),
	}
	rules.registry.Store(registry)
	return rules
}

// NewActiveChildRulesWithOverrides loads saved limits over the base registry.
func NewActiveChildRulesWithOverrides(
	base *managedapps.Registry,
	overrides []policy.AppLimitOverride,
	save func(string, string, time.Duration) error,
	deleteOverride func(string, string) error,
	storedApps ...policy.StoredAppRule,
) (*ActiveChildRules, error) {
	registry, err := base.WithAppLimitOverrides(overrides)
	if err != nil {
		return nil, err
	}

	rules := NewActiveChildRules(base, save)
	for _, app := range storedApps {
		key := appLimitKey{childID: app.ChildID, appID: app.AppID}
		rules.storedApps[key] = struct{}{}
	}

	rules.delete = deleteOverride
	for _, override := range overrides {
		key := appLimitKey{childID: override.ChildID, appID: override.AppID}
		rules.overrides[key] = override
	}
	rules.registry.Store(registry)
	return rules, nil
}

// PrepareChildAppRuleDelete validates a deletion and returns the proposed registry.
func PrepareChildAppRuleDelete(
	registry *managedapps.Registry,
	request ChildAppRuleDelete,
) (*managedapps.Registry, error) {
	current, err := readChildRules(registry.Profile, request.ChildID)
	if err != nil {
		return nil, err
	}
	if request.ExpectedRevision == "" {
		return nil, errors.New("expected rule revision is required")
	}
	if request.ExpectedRevision != current.Revision {
		return nil, ErrChildRulesConflict
	}

	return withoutChildApp(registry, appLimitKey{
		childID: request.ChildID,
		appID:   request.AppID,
	})
}

// CreateChildAppRule saves a new app and publishes the updated registry.
func (r *ActiveChildRules) CreateChildAppRule(
	request ChildAppRuleCreate,
	insert func(policy.StoredAppRule) error,
) (ChildRules, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if insert == nil {
		return ChildRules{}, errors.New("app rule storage unavailable")
	}

	current := r.Registry()
	proposed, err := PrepareChildAppRule(current, request)
	if err != nil {
		return ChildRules{}, err
	}

	// Add only the new app to the base profile so existing overrides stay separate.
	baseProfile, found := r.base.Profile(request.ChildID)
	if !found {
		return ChildRules{}, ErrChildRulesNotFound
	}
	baseProfile.Apps = append(baseProfile.Apps, proposed.Apps[len(proposed.Apps)-1])
	nextBase, err := r.base.WithChildProfile(baseProfile)
	if err != nil {
		return ChildRules{}, err
	}
	nextActive, err := current.WithChildProfile(proposed)
	if err != nil {
		return ChildRules{}, err
	}

	updated, err := readChildRules(nextActive.Profile, request.ChildID)
	if err != nil {
		return ChildRules{}, err
	}
	definition, err := json.Marshal(request.App)
	if err != nil {
		return ChildRules{}, fmt.Errorf("encode app rule: %w", err)
	}
	if err := insert(policy.StoredAppRule{
		ChildID:    request.ChildID,
		AppID:      request.App.ID,
		Definition: string(definition),
	}); err != nil {
		return ChildRules{}, fmt.Errorf("save app rule: %w", err)
	}

	key := appLimitKey{childID: request.ChildID, appID: request.App.ID}
	r.storedApps[key] = struct{}{}

	r.base = nextBase
	r.registry.Store(nextActive)
	return updated, nil
}

// Registry returns the current registry snapshot.
func (r *ActiveChildRules) Registry() *managedapps.Registry {
	return r.registry.Load()
}

// ReplaceBrokerRegistry publishes a validated registry loaded from the broker.
func (r *ActiveChildRules) ReplaceBrokerRegistry(registry *managedapps.Registry) {
	r.registry.Store(registry)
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

	key := appLimitKey{childID: update.ChildID, appID: update.AppID}
	r.overrides[key] = policy.AppLimitOverride{
		ChildID: update.ChildID,
		AppID:   update.AppID,
		Limit:   limit,
	}

	r.registry.Store(next)
	return updated, nil
}

// ResetAppLimit removes a saved app limit if the revision is current.
func (r *ActiveChildRules) ResetAppLimit(request AppLimitReset) (ChildRules, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	current, err := r.ChildRules(request.ChildID)
	if err != nil {
		return ChildRules{}, err
	}
	// Zero is valid and lets us reuse the target and revision checks.
	if _, err := ValidateAppLimitUpdate(current, AppLimitUpdate{
		ChildID:          request.ChildID,
		AppID:            request.AppID,
		ExpectedRevision: request.ExpectedRevision,
	}); err != nil {
		return ChildRules{}, err
	}

	key := appLimitKey{childID: request.ChildID, appID: request.AppID}
	if _, found := r.overrides[key]; !found {
		return current, nil
	}
	if r.delete == nil {
		return ChildRules{}, errors.New("app limit deletion unavailable")
	}

	remaining := make([]policy.AppLimitOverride, 0, len(r.overrides)-1)
	for candidate, override := range r.overrides {
		if candidate != key {
			remaining = append(remaining, override)
		}
	}
	next, err := r.base.WithAppLimitOverrides(remaining)
	if err != nil {
		return ChildRules{}, err
	}
	updated, err := readChildRules(next.Profile, request.ChildID)
	if err != nil {
		return ChildRules{}, err
	}

	if err := r.delete(request.ChildID, request.AppID); err != nil {
		return ChildRules{}, fmt.Errorf("reset app limit: %w", err)
	}
	delete(r.overrides, key)
	r.registry.Store(next)
	return updated, nil
}

// DeleteChildAppRule removes a stored app if the expected revision is current.
func (r *ActiveChildRules) DeleteChildAppRule(
	request ChildAppRuleDelete,
	deleteRule func(string, string) error,
) (ChildRules, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if deleteRule == nil {
		return ChildRules{}, errors.New("app rule deletion unavailable")
	}
	current := r.Registry()
	rules, err := readChildRules(current.Profile, request.ChildID)
	if err != nil {
		return ChildRules{}, err
	}
	if request.ExpectedRevision == "" {
		return ChildRules{}, errors.New("expected rule revision is required")
	}
	if request.ExpectedRevision != rules.Revision {
		return ChildRules{}, ErrChildRulesConflict
	}

	key := appLimitKey{childID: request.ChildID, appID: request.AppID}
	if _, found := r.storedApps[key]; !found {
		return ChildRules{}, errors.New("only stored app rules can be deleted")
	}
	nextBase, err := withoutChildApp(r.base, key)
	if err != nil {
		return ChildRules{}, err
	}
	nextActive, err := withoutChildApp(current, key)
	if err != nil {
		return ChildRules{}, err
	}
	updated, err := readChildRules(nextActive.Profile, request.ChildID)
	if err != nil {
		return ChildRules{}, err
	}

	if err := deleteRule(request.ChildID, request.AppID); err != nil {
		return ChildRules{}, fmt.Errorf("delete app rule: %w", err)
	}
	delete(r.storedApps, key)
	delete(r.overrides, key)
	r.base = nextBase
	r.registry.Store(nextActive)
	return updated, nil
}

func withoutChildApp(registry *managedapps.Registry, key appLimitKey) (*managedapps.Registry, error) {
	profile, found := registry.Profile(key.childID)
	if !found {
		return nil, ErrChildRulesNotFound
	}
	index := slices.IndexFunc(profile.Apps, func(app managedapps.App) bool {
		return app.ID == key.appID
	})
	if index < 0 {
		return nil, errors.New("stored app rule is missing from the registry")
	}
	profile.Apps = slices.Delete(profile.Apps, index, index+1)
	return registry.WithChildProfile(profile)
}

// ChildAppRuleEdit replaces the settings of an existing stored app.
type ChildAppRuleEdit struct {
	ChildID          string
	ExpectedRevision string
	App              AppRuleInput
}

func preserveOmittedWebsites(input *AppRuleInput, current ChildRules) {
	if input.Websites != nil {
		return
	}
	for _, app := range current.Apps {
		if app.ID != input.ID {
			continue
		}
		for _, site := range app.Websites {
			website := WebsiteRuleInput{
				ID:       site.ID,
				Hostname: site.Hostname,
			}
			if site.Policy != nil {
				website.Policy = &AppTimePolicyInput{
					WeekdayWindows:  site.Policy.WeekdayWindows,
					WeekendWindows:  site.Policy.WeekendWindows,
					AppLimitMinutes: site.Policy.AppLimitMinutes,
				}
			}
			input.Websites = append(input.Websites, website)
		}
		return
	}
}

// PrepareChildAppRuleEdit validates an edit and returns the proposed registry.
func PrepareChildAppRuleEdit(
	registry *managedapps.Registry,
	request ChildAppRuleEdit,
) (*managedapps.Registry, error) {
	current, err := readChildRules(registry.Profile, request.ChildID)
	if err != nil {
		return nil, err
	}
	if request.ExpectedRevision == "" {
		return nil, errors.New("expected rule revision is required")
	}
	if request.ExpectedRevision != current.Revision {
		return nil, ErrChildRulesConflict
	}

	profile, found := registry.Profile(request.ChildID)
	if !found {
		return nil, ErrChildRulesNotFound
	}
	preserveOmittedWebsites(&request.App, current)
	app, err := request.App.BuildApp(profile)
	if err != nil {
		return nil, err
	}
	return replaceChildApp(registry, appLimitKey{
		childID: request.ChildID,
		appID:   request.App.ID,
	}, app)
}

// EditChildAppRule saves and publishes an edited stored app.
func (r *ActiveChildRules) EditChildAppRule(
	request ChildAppRuleEdit,
	save func(policy.StoredAppRule) error,
) (ChildRules, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if save == nil {
		return ChildRules{}, errors.New("app rule storage unavailable")
	}
	current := r.Registry()
	rules, err := readChildRules(current.Profile, request.ChildID)
	if err != nil {
		return ChildRules{}, err
	}
	if request.ExpectedRevision == "" {
		return ChildRules{}, errors.New("expected rule revision is required")
	}
	if request.ExpectedRevision != rules.Revision {
		return ChildRules{}, ErrChildRulesConflict
	}

	key := appLimitKey{childID: request.ChildID, appID: request.App.ID}
	if _, found := r.storedApps[key]; !found {
		return ChildRules{}, errors.New("only stored app rules can be edited")
	}

	baseProfile, found := r.base.Profile(key.childID)
	if !found {
		return ChildRules{}, ErrChildRulesNotFound
	}
	preserveOmittedWebsites(&request.App, rules)
	app, err := request.App.BuildApp(baseProfile)
	if err != nil {
		return ChildRules{}, err
	}
	nextBase, err := replaceChildApp(r.base, key, app)
	if err != nil {
		return ChildRules{}, err
	}
	nextActive, err := replaceChildApp(current, key, app)
	if err != nil {
		return ChildRules{}, err
	}
	updated, err := readChildRules(nextActive.Profile, key.childID)
	if err != nil {
		return ChildRules{}, err
	}
	definition, err := json.Marshal(request.App)
	if err != nil {
		return ChildRules{}, fmt.Errorf("encode app rule: %w", err)
	}
	if err := save(policy.StoredAppRule{
		ChildID: key.childID, AppID: key.appID, Definition: string(definition),
	}); err != nil {
		return ChildRules{}, fmt.Errorf("save edited app rule: %w", err)
	}

	delete(r.overrides, key)
	r.base = nextBase
	r.registry.Store(nextActive)
	return updated, nil
}

func replaceChildApp(registry *managedapps.Registry, key appLimitKey, app managedapps.App) (*managedapps.Registry, error) {
	profile, found := registry.Profile(key.childID)
	if !found {
		return nil, ErrChildRulesNotFound
	}
	index := slices.IndexFunc(profile.Apps, func(existing managedapps.App) bool {
		return existing.ID == key.appID
	})
	if index < 0 {
		return nil, errors.New("stored app rule is missing from the registry")
	}
	profile.Apps[index] = app
	return registry.WithChildProfile(profile)
}
