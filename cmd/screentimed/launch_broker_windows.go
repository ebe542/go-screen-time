package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sys/windows"

	"github.com/ebe542/go-screen-time/internal/control"
	"github.com/ebe542/go-screen-time/internal/managedapps"
	"github.com/ebe542/go-screen-time/internal/observationpipe"
	"github.com/ebe542/go-screen-time/internal/policy"
	"github.com/ebe542/go-screen-time/internal/storage/sqlite"
)

type launchBrokerConfig struct {
	ExeEnforcementMode     string              `json:"exe_enforcement_mode"`
	Baseline               []string            `json:"baseline"`
	Children               []launchBrokerChild `json:"children"`
	CloseHelperPath        string              `json:"close_helper_path"`
	RestartObservationPipe string              `json:"restart_observation_pipe"`
	RulesDB                string              `json:"rules_db"`
}

type launchBrokerChild struct {
	SID  string            `json:"sid"`
	Apps []launchBrokerApp `json:"apps"`
}

type launchBrokerApp struct {
	ID              string   `json:"id"`
	ExecutablePaths []string `json:"executable_paths"`
}

func runLaunchPolicyBroker(
	ctx context.Context,
	configPath, rulesPath string,
	ready func(),
	serve func(
		context.Context,
		func(),
		func(map[string][]string, map[string]string) ([]byte, error),
		func(context.Context, observationpipe.HelperLossCloseRequest) error,
		func(context.Context, observationpipe.HelperRestartRequest) error,
		func(context.Context) ([]managedapps.ChildProfile, error),
		func(context.Context, control.AppLimitUpdate) (control.ChildRules, error),
		func(context.Context, control.ChildAppRuleCreate) (control.ChildRules, error),
		func(context.Context, control.ChildAppRuleEdit) (control.ChildRules, error),
		func(context.Context, control.ChildAppRuleDelete) (control.ChildRules, error),
		func(context.Context) (json.RawMessage, error),
	) error,
	startClose func(context.Context, string, string, string, []string) error,
	startRestart func(context.Context, string, string, string, string) error,
) error {
	config, err := loadLaunchBrokerStartupConfig(configPath, rulesPath)
	if err != nil {
		return err
	}
	if config.CloseHelperPath != "" {
		if !filepath.IsAbs(config.CloseHelperPath) {
			return errors.New("close_helper_path must be absolute")
		}
		info, err := os.Stat(config.CloseHelperPath)
		if err != nil {
			return fmt.Errorf("check close_helper_path: %w", err)
		}
		if !info.Mode().IsRegular() {
			return errors.New("close_helper_path must point to a regular file")
		}
		if startClose == nil {
			return errors.New("close_helper_path requires a close process starter")
		}
	}

	if config.RestartObservationPipe != "" {
		if config.CloseHelperPath == "" || startRestart == nil {
			return errors.New("restart_observation_pipe requires close_helper_path and a restart process starter")
		}
		if err := observationpipe.ValidateLocalPipeName(config.RestartObservationPipe); err != nil {
			return fmt.Errorf("invalid restart_observation_pipe: %w", err)
		}
	}

	exeMode, err := launchExeEnforcementMode(config.ExeEnforcementMode)
	if err != nil {
		return err
	}

	registry, _, err := loadLaunchBrokerRegistry(config)
	if err != nil {
		return err
	}
	var readRules func(context.Context) ([]managedapps.ChildProfile, error)
	currentRegistry := func(ctx context.Context) (*managedapps.Registry, error) {
		if readRules == nil {
			return registry, nil
		}
		profiles, err := readRules(ctx)
		if err != nil {
			return nil, fmt.Errorf("read current launch rules: %w", err)
		}
		return managedapps.NewRegistry(profiles)
	}

	var closeApps func(context.Context, observationpipe.HelperLossCloseRequest) error
	if config.CloseHelperPath != "" {
		closeApps = func(ctx context.Context, request observationpipe.HelperLossCloseRequest) error {
			current, err := currentRegistry(ctx)
			if err != nil {
				return err
			}
			return closeAppsAfterHelperLoss(ctx, current, config.CloseHelperPath, request, startClose)
		}
	}

	build := func(grants map[string][]string, revisions map[string]string) ([]byte, error) {
		current, err := currentRegistry(ctx)
		if err != nil {
			return nil, err
		}
		filtered := make(map[string][]string, len(grants))
		for sid, requested := range grants {
			profile, ok := current.Profile(sid)
			if !ok {
				return nil, fmt.Errorf("unknown child SID %q", sid)
			}
			if config.RulesDB != "" {
				rules, err := control.NewActiveChildRules(current, nil).ChildRules(sid)
				if err != nil {
					return nil, err
				}
				if revisions[sid] != rules.Revision {
					filtered[sid] = []string{}
					continue
				}
			}

			registered := make(map[string]bool, len(profile.Apps))
			for _, app := range profile.Apps {
				registered[app.ID] = true
			}

			approved := make([]string, 0, len(requested))
			for _, id := range requested {
				if !registered[id] {
					log.Printf("ignoring unknown launch app ID %q for child %q", id, sid)
					continue
				}
				approved = append(approved, id)
			}
			filtered[sid] = approved
		}

		return managedapps.BuildGrantedLaunchPolicyXMLWithMode(
			current, config.Baseline, filtered, exeMode,
		)
	}
	var restartHelper func(context.Context, observationpipe.HelperRestartRequest) error
	if config.RestartObservationPipe != "" {
		restartHelper = func(ctx context.Context, request observationpipe.HelperRestartRequest) error {
			sessionID, err := strconv.ParseUint(request.SessionID, 10, 32)
			if err != nil || sessionID == 0 || strconv.FormatUint(sessionID, 10) != request.SessionID {
				return fmt.Errorf("invalid interactive session ID %q", request.SessionID)
			}
			if _, ok := registry.Profile(request.ChildSID); !ok {
				return errors.New("helper restart requires an enrolled child account")
			}
			return startRestart(ctx, config.CloseHelperPath, request.ChildSID,
				request.SessionID, config.RestartObservationPipe)
		}
	}
	var updateLimit func(context.Context, control.AppLimitUpdate) (control.ChildRules, error)
	var createApp func(context.Context, control.ChildAppRuleCreate) (control.ChildRules, error)
	var editApp func(context.Context, control.ChildAppRuleEdit) (control.ChildRules, error)
	var deleteApp func(context.Context, control.ChildAppRuleDelete) (control.ChildRules, error)
	var readObservationSettings func(context.Context) (json.RawMessage, error)

	if config.RulesDB != "" {
		db, err := sqlite.OpenRuleDatabase(config.RulesDB)
		if err != nil {
			return fmt.Errorf("open rules_db for updates: %w", err)
		}
		defer db.Close()

		if rulesPath != "" {
			readObservationSettings = func(ctx context.Context) (json.RawMessage, error) {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				settings, err := db.ObservationSettings()
				if err != nil {
					return nil, err
				}
				return json.Marshal(settings)
			}
		}
		readRules = func(ctx context.Context) ([]managedapps.ChildProfile, error) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return db.Profiles()
		}
		updateLimit = func(ctx context.Context, update control.AppLimitUpdate) (control.ChildRules, error) {
			if err := ctx.Err(); err != nil {
				return control.ChildRules{}, err
			}
			return updateBrokerAppLimit(db, update)
		}
		createApp = func(ctx context.Context, request control.ChildAppRuleCreate) (control.ChildRules, error) {
			if err := ctx.Err(); err != nil {
				return control.ChildRules{}, err
			}
			return createBrokerAppRule(db, config.Baseline, request)
		}
		editApp = func(ctx context.Context, request control.ChildAppRuleEdit) (control.ChildRules, error) {
			if err := ctx.Err(); err != nil {
				return control.ChildRules{}, err
			}
			return editBrokerAppRule(db, config.Baseline, request)
		}
		deleteApp = func(ctx context.Context, request control.ChildAppRuleDelete) (control.ChildRules, error) {
			if err := ctx.Err(); err != nil {
				return control.ChildRules{}, err
			}
			return deleteBrokerAppRule(db, config.Baseline, request)
		}
	}

	return serve(ctx, ready, build, closeApps, restartHelper, readRules,
		updateLimit, createApp, editApp, deleteApp, readObservationSettings)
}

func closeAppsAfterHelperLoss(
	ctx context.Context,
	registry *managedapps.Registry,
	helperPath string,
	request observationpipe.HelperLossCloseRequest,
	start func(context.Context, string, string, string, []string) error,
) error {
	sessionID, err := strconv.ParseUint(request.SessionID, 10, 32)
	if err != nil || sessionID == 0 || strconv.FormatUint(sessionID, 10) != request.SessionID {
		return fmt.Errorf("invalid interactive session ID %q", request.SessionID)
	}
	if len(request.AppIDs) == 0 {
		return errors.New("helper-loss close requires at least one app ID")
	}
	if !filepath.IsAbs(helperPath) {
		return errors.New("helper-loss close requires an absolute configured helper path")
	}

	paths, err := registry.ResolveLaunchAppPaths(request.ChildSID, request.AppIDs)
	if err != nil {
		return fmt.Errorf("resolve helper-loss close apps: %w", err)
	}

	return start(ctx, helperPath, request.ChildSID, request.SessionID, paths)
}

func loadLaunchBrokerConfig(configPath string) (launchBrokerConfig, error) {
	if !filepath.IsAbs(configPath) {
		return launchBrokerConfig{}, errors.New("launch broker requires an absolute config path")
	}

	file, err := os.Open(configPath)
	if err != nil {
		return launchBrokerConfig{}, fmt.Errorf("open launch broker config: %w", err)
	}
	defer file.Close()

	var config launchBrokerConfig
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&config); err != nil {
		return launchBrokerConfig{}, fmt.Errorf("decode launch broker config: %w", err)
	}
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF {
		return launchBrokerConfig{}, errors.New("launch broker config must contain exactly one JSON document")
	}
	return config, nil
}

func loadLaunchBrokerStartupConfig(configPath, rulesPath string) (launchBrokerConfig, error) {
	if rulesPath == "" {
		return loadLaunchBrokerConfig(configPath)
	}
	if configPath != "" {
		return launchBrokerConfig{}, errors.New("choose either broker JSON or the rule database")
	}
	if !filepath.IsAbs(rulesPath) {
		return launchBrokerConfig{}, errors.New("launch broker rules database path must be absolute")
	}

	settings, err := sqlite.ReadBrokerSettings(rulesPath)
	if err != nil {
		return launchBrokerConfig{}, fmt.Errorf("load broker settings from rule database: %w", err)
	}
	return launchBrokerConfig{
		ExeEnforcementMode:     settings.ExeEnforcementMode,
		Baseline:               settings.Baseline,
		CloseHelperPath:        settings.CloseHelperPath,
		RestartObservationPipe: settings.RestartObservationPipe,
		RulesDB:                rulesPath,
	}, nil
}

func createBrokerAppRule(
	db *sqlite.RuleDatabase,
	baseline []string,
	request control.ChildAppRuleCreate,
) (control.ChildRules, error) {
	return saveBrokerAppRule(db, baseline, request.ChildID, func(registry *managedapps.Registry) (*managedapps.Registry, error) {
		proposed, err := control.PrepareChildAppRule(registry, request)
		if err != nil {
			return nil, err
		}
		return registry.WithChildProfile(proposed)
	})
}

func editBrokerAppRule(
	db *sqlite.RuleDatabase,
	baseline []string,
	request control.ChildAppRuleEdit,
) (control.ChildRules, error) {
	return saveBrokerAppRule(db, baseline, request.ChildID, func(registry *managedapps.Registry) (*managedapps.Registry, error) {
		return control.PrepareChildAppRuleEdit(registry, request)
	})
}

func deleteBrokerAppRule(
	db *sqlite.RuleDatabase,
	baseline []string,
	request control.ChildAppRuleDelete,
) (control.ChildRules, error) {
	return saveBrokerAppRule(db, baseline, request.ChildID, func(registry *managedapps.Registry) (*managedapps.Registry, error) {
		return control.PrepareChildAppRuleDelete(registry, request)
	})
}

func saveBrokerAppRule(
	db *sqlite.RuleDatabase,
	baseline []string,
	childID string,
	prepare func(*managedapps.Registry) (*managedapps.Registry, error),
) (control.ChildRules, error) {
	profiles, err := db.Profiles()
	if err != nil {
		return control.ChildRules{}, fmt.Errorf("read rule snapshot: %w", err)
	}
	registry, err := managedapps.NewRegistry(profiles)
	if err != nil {
		return control.ChildRules{}, fmt.Errorf("validate rule snapshot: %w", err)
	}

	next, err := prepare(registry)
	if err != nil {
		return control.ChildRules{}, err
	}
	if _, err := managedapps.BuildLaunchPolicyXML(next, baseline); err != nil {
		return control.ChildRules{}, fmt.Errorf("validate launch paths: %w", err)
	}
	updated, err := control.NewActiveChildRules(next, nil).ChildRules(childID)
	if err != nil {
		return control.ChildRules{}, err
	}

	proposed, found := next.Profile(childID)
	if !found {
		return control.ChildRules{}, control.ErrChildRulesNotFound
	}
	replacement := slices.Clone(profiles)
	for i, profile := range replacement {
		if profile.SID == childID {
			replacement[i] = proposed
			break
		}
	}
	if err := db.ReplaceProfiles(profiles, replacement); err != nil {
		if errors.Is(err, sqlite.ErrRuleSnapshotConflict) {
			return control.ChildRules{}, control.ErrChildRulesConflict
		}
		return control.ChildRules{}, fmt.Errorf("save app rule: %w", err)
	}
	return updated, nil
}

func updateBrokerAppLimit(
	db *sqlite.RuleDatabase,
	update control.AppLimitUpdate,
) (control.ChildRules, error) {
	profiles, err := db.Profiles()
	if err != nil {
		return control.ChildRules{}, fmt.Errorf("read rule snapshot: %w", err)
	}
	registry, err := managedapps.NewRegistry(profiles)
	if err != nil {
		return control.ChildRules{}, fmt.Errorf("validate rule snapshot: %w", err)
	}

	current, err := control.NewActiveChildRules(registry, nil).ChildRules(update.ChildID)
	if err != nil {
		return control.ChildRules{}, err
	}
	limit, err := control.ValidateAppLimitUpdate(current, update)
	if err != nil {
		return control.ChildRules{}, err
	}

	next, err := registry.WithAppLimitOverrides([]policy.AppLimitOverride{{
		ChildID: update.ChildID,
		AppID:   update.AppID,
		Limit:   limit,
	}})
	if err != nil {
		return control.ChildRules{}, err
	}
	updated, err := control.NewActiveChildRules(next, nil).ChildRules(update.ChildID)
	if err != nil {
		return control.ChildRules{}, err
	}

	updatedProfile, ok := next.Profile(update.ChildID)
	if !ok {
		return control.ChildRules{}, control.ErrChildRulesNotFound
	}
	replacement := slices.Clone(profiles)
	for i, profile := range replacement {
		if profile.SID == update.ChildID {
			replacement[i] = updatedProfile
			break
		}
	}

	if err := db.ReplaceProfiles(profiles, replacement); err != nil {
		if errors.Is(err, sqlite.ErrRuleSnapshotConflict) {
			return control.ChildRules{}, control.ErrChildRulesConflict
		}
		return control.ChildRules{}, fmt.Errorf("save app limit: %w", err)
	}
	return updated, nil
}

func launchExeEnforcementMode(mode string) (string, error) {
	switch mode {
	case "":
		return "AuditOnly", nil
	case "AuditOnly", "Enabled":
		return mode, nil
	default:
		return "", fmt.Errorf("invalid exe_enforcement_mode %q", mode)
	}
}

func loadLaunchBrokerRegistry(config launchBrokerConfig) (*managedapps.Registry, []managedapps.ChildProfile, error) {
	if config.RulesDB == "" {
		registry, err := buildLaunchBrokerRegistry(config)
		return registry, nil, err
	}
	if !filepath.IsAbs(config.RulesDB) {
		return nil, nil, errors.New("rules_db must be absolute")
	}

	profiles, err := sqlite.ReadRuleProfiles(config.RulesDB)
	if err != nil {
		return nil, nil, fmt.Errorf("read rules_db: %w", err)
	}
	if len(profiles) == 0 {
		return nil, nil, errors.New("rule database is not initialized")
	}

	config.Children = brokerChildrenFromProfiles(profiles)
	registry, err := buildLaunchBrokerRegistry(config)
	if err != nil {
		return nil, nil, err
	}
	return registry, profiles, nil
}

func brokerChildrenFromProfiles(profiles []managedapps.ChildProfile) []launchBrokerChild {
	children := make([]launchBrokerChild, 0, len(profiles))
	for _, profile := range profiles {
		child := launchBrokerChild{SID: profile.SID}
		for _, app := range profile.Apps {
			child.Apps = append(child.Apps, launchBrokerApp{
				ID:              app.ID,
				ExecutablePaths: app.ExecutablePaths,
			})
		}
		children = append(children, child)
	}
	return children
}

func buildLaunchBrokerRegistry(config launchBrokerConfig) (*managedapps.Registry, error) {
	profiles := make([]managedapps.ChildProfile, 0, len(config.Children))
	for _, child := range config.Children {
		sid, err := windows.StringToSid(child.SID)
		if err != nil || sid.String() != child.SID ||
			!strings.HasPrefix(child.SID, "S-1-5-21-") ||
			strings.Count(child.SID, "-") != 7 {
			return nil, fmt.Errorf("invalid child account SID %q", child.SID)
		}

		profile := managedapps.ChildProfile{SID: child.SID}
		for _, app := range child.Apps {
			if len(app.ExecutablePaths) == 0 {
				return nil, fmt.Errorf("app %q for child %q requires an executable path", app.ID, child.SID)
			}
			profile.Apps = append(profile.Apps, managedapps.App{
				ID:              app.ID,
				ExecutablePaths: app.ExecutablePaths,
			})
		}
		profiles = append(profiles, profile)
	}

	registry, err := managedapps.NewRegistry(profiles)
	if err != nil {
		return nil, fmt.Errorf("load launch broker registry: %w", err)
	}
	if _, err := managedapps.BuildLaunchPolicyXML(registry, config.Baseline); err != nil {
		return nil, fmt.Errorf("validate launch broker paths: %w", err)
	}

	return registry, nil
}
