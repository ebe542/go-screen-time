package observationservice

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/ebe542/go-screen-time/internal/control"
	"github.com/ebe542/go-screen-time/internal/managedapps"
	"github.com/ebe542/go-screen-time/internal/policy"
	"github.com/ebe542/go-screen-time/internal/storage/sqlite"
)

type profileConfig struct {
	Children []childConfig       `json:"children"`
	Parents  *parentAccessConfig `json:"parents"`
	Bonus    *bonusConfig        `json:"bonus"`
}

type bonusConfig struct {
	PCID                  string   `json:"pc_id"`
	PCPrivateKeyFile      string   `json:"pc_private_key_file"`
	TrustedParentKeyFiles []string `json:"trusted_parent_key_files"`
}

type parentAccessConfig struct {
	AllowedSIDs      []string `json:"allowed_sids"`
	PasswordVerifier string   `json:"password_verifier"`
}

type childConfig struct {
	SID    string                 `json:"sid"`
	Budget *budgetConfig          `json:"daily_budget"`
	Break  *breakConfig           `json:"break"`
	Apps   []control.AppRuleInput `json:"apps"`
}

type budgetConfig struct {
	WeekdayMinutes *int64 `json:"weekday_minutes"`
	WeekendMinutes *int64 `json:"weekend_minutes"`
}

type breakConfig struct {
	AfterMinutes    int64 `json:"after_minutes"`
	DurationMinutes int64 `json:"duration_minutes"`
}

// LoadRegistry reads one JSON configuration and builds the child allowlists.
func LoadRegistry(reader io.Reader) (*managedapps.Registry, error) {
	registry, _, err := LoadServiceConfig(reader)
	return registry, err
}

func LoadServiceConfig(reader io.Reader) (*managedapps.Registry, *control.ParentLogin, error) {
	config, err := decodeServiceConfig(reader)
	if err != nil {
		return nil, nil, err
	}
	return buildServiceConfig(config)
}

// LoadRuleInitializationConfig reads the child profiles and settings for a fresh rule database.
func LoadRuleInitializationConfig(
	reader io.Reader,
	profilePath string,
) (*managedapps.Registry, sqlite.ObservationSettings, error) {
	config, err := decodeServiceConfig(reader)
	if err != nil {
		return nil, sqlite.ObservationSettings{}, err
	}
	registry, _, err := buildServiceConfig(config)
	if err != nil {
		return nil, sqlite.ObservationSettings{}, err
	}

	var settings sqlite.ObservationSettings
	if config.Parents != nil {
		settings.Parents = &sqlite.ParentSettings{
			AllowedSIDs:      config.Parents.AllowedSIDs,
			PasswordVerifier: config.Parents.PasswordVerifier,
		}
	}
	if config.Bonus != nil {
		absoluteProfile, err := filepath.Abs(profilePath)
		if err != nil {
			return nil, sqlite.ObservationSettings{}, fmt.Errorf("resolve initial profile path: %w", err)
		}
		base := filepath.Dir(absoluteProfile)
		pcKey, err := resolveInitialBonusKeyPath(base, config.Bonus.PCPrivateKeyFile)
		if err != nil {
			return nil, sqlite.ObservationSettings{}, fmt.Errorf("bonus.pc_private_key_file: %w", err)
		}
		parents := make([]string, 0, len(config.Bonus.TrustedParentKeyFiles))
		for i, path := range config.Bonus.TrustedParentKeyFiles {
			absolute, err := resolveInitialBonusKeyPath(base, path)
			if err != nil {
				return nil, sqlite.ObservationSettings{}, fmt.Errorf("bonus.trusted_parent_key_files[%d]: %w", i, err)
			}
			parents = append(parents, absolute)
		}
		settings.Bonus = &sqlite.BonusSettings{
			PCID:                  config.Bonus.PCID,
			PCPrivateKeyFile:      pcKey,
			TrustedParentKeyFiles: parents,
		}
	}
	return registry, settings, nil
}

func resolveInitialBonusKeyPath(base, path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", errors.New("key file path is required")
	}
	if filepath.IsAbs(path) {
		return filepath.Clean(path), nil
	}
	return filepath.Join(base, path), nil
}

func decodeServiceConfig(reader io.Reader) (profileConfig, error) {
	decoder := json.NewDecoder(reader)
	decoder.DisallowUnknownFields()

	var config profileConfig
	if err := decoder.Decode(&config); err != nil {
		return profileConfig{}, fmt.Errorf("decode service configuration: %w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return profileConfig{}, errors.New("expected a single JSON configuration document")
	}
	if config.Children == nil {
		return profileConfig{}, errors.New("configuration requires a children array")
	}
	return config, nil
}

func buildServiceConfig(config profileConfig) (*managedapps.Registry, *control.ParentLogin, error) {
	profiles := make([]managedapps.ChildProfile, 0, len(config.Children))
	for _, child := range config.Children {
		profile, err := child.buildProfile()
		if err != nil {
			return nil, nil, fmt.Errorf("configure child %q: %w", child.SID, err)
		}
		profiles = append(profiles, profile)
	}
	registry, err := managedapps.NewRegistry(profiles)
	if err != nil {
		return nil, nil, err
	}

	if config.Parents == nil {
		return registry, nil, nil
	}
	parents := config.Parents
	if len(parents.AllowedSIDs) == 0 {
		return nil, nil, errors.New("parents.allowed_sids requires at least one account")
	}
	for _, sid := range parents.AllowedSIDs {
		if sid == "" || strings.TrimSpace(sid) != sid {
			return nil, nil, errors.New("parents.allowed_sids requires non-blank SIDs without surrounding whitespace")
		}
		for _, child := range config.Children {
			if strings.EqualFold(sid, child.SID) {
				return nil, nil, errors.New("a child account cannot have parent access")
			}
		}
	}

	verify, err := control.NewParentPasswordVerifier(parents.PasswordVerifier)
	if err != nil {
		return nil, nil, fmt.Errorf("parents.password_verifier: %w", err)
	}
	auth := control.NewParentAuthenticator(parents.AllowedSIDs, verify)
	return registry, control.NewParentLogin(auth), nil
}

func (c childConfig) buildProfile() (managedapps.ChildProfile, error) {
	profile := managedapps.ChildProfile{SID: c.SID}

	var budget policy.DailyBudget
	if c.Budget != nil {
		if c.Budget.WeekdayMinutes == nil || c.Budget.WeekendMinutes == nil {
			return managedapps.ChildProfile{}, errors.New("daily_budget requires weekday_minutes and weekend_minutes")
		}

		weekday, err := minutesDuration(*c.Budget.WeekdayMinutes)
		if err != nil {
			return managedapps.ChildProfile{}, fmt.Errorf("weekday budget: %w", err)
		}
		weekend, err := minutesDuration(*c.Budget.WeekendMinutes)
		if err != nil {
			return managedapps.ChildProfile{}, fmt.Errorf("weekend budget: %w", err)
		}
		budget = policy.DailyBudget{WeekdayLimit: weekday, WeekendLimit: weekend}
		profile.DailyBudget = &budget
	}

	if c.Break != nil {
		after, err := minutesDuration(c.Break.AfterMinutes)
		if err != nil || after == 0 {
			return managedapps.ChildProfile{}, errors.New("break.after_minutes must be a positive duration")
		}
		duration, err := minutesDuration(c.Break.DurationMinutes)
		if err != nil || duration == 0 {
			return managedapps.ChildProfile{}, errors.New("break.duration_minutes must be a positive duration")
		}
		profile.BreakRule = policy.BreakRule{After: after, Duration: duration}
	}

	for _, configured := range c.Apps {
		if len(configured.ExecutablePaths) == 0 {
			return managedapps.ChildProfile{}, fmt.Errorf("app %q requires an executable path", configured.ID)
		}
		app := managedapps.App{
			ID:              configured.ID,
			ExecutablePaths: configured.ExecutablePaths,
		}
		if configured.Policy != nil {
			if c.Budget == nil {
				return managedapps.ChildProfile{}, fmt.Errorf("time-limited app %q requires a daily_budget", app.ID)
			}
			access, err := configured.Policy.BuildPolicy(budget)
			if err != nil {
				return managedapps.ChildProfile{}, fmt.Errorf("configure app %q: %w", app.ID, err)
			}
			app.Policy = access
		}
		profile.Apps = append(profile.Apps, app)
	}

	return profile, nil
}

func minutesDuration(minutes int64) (time.Duration, error) {
	const maxMinutes = (1<<63 - 1) / int64(time.Minute)
	if minutes < 0 || minutes > maxMinutes {
		return 0, fmt.Errorf("minutes out of range: %d", minutes)
	}
	return time.Duration(minutes) * time.Minute, nil
}
