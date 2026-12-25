package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ebe542/go-screen-time/internal/control"
	"github.com/ebe542/go-screen-time/internal/managedapps"
	"github.com/ebe542/go-screen-time/internal/observationservice"
	"github.com/ebe542/go-screen-time/internal/storage/sqlite"
)

func initializeRules(profilePath, brokerPath, rulePath string) error {
	file, err := os.Open(profilePath)
	if err != nil {
		return fmt.Errorf("open initial profiles: %w", err)
	}
	defer file.Close()

	registry, observation, err := observationservice.LoadRuleInitializationConfig(file, profilePath)
	if err != nil {
		return fmt.Errorf("load initial profiles: %w", err)
	}
	config, err := loadLaunchBrokerConfig(brokerPath)
	if err != nil {
		return err
	}
	if len(config.Children) != 0 || config.RulesDB != "" {
		return errors.New("initial broker configuration must omit children and rules_db")
	}
	mode, err := launchExeEnforcementMode(config.ExeEnforcementMode)
	if err != nil {
		return err
	}

	profiles := ruleProfiles(registry)
	config.Children = brokerChildrenFromProfiles(profiles)
	if _, err := buildLaunchBrokerRegistry(config); err != nil {
		return err
	}
	if err := checkRuleDestination(rulePath, profilePath, brokerPath); err != nil {
		return err
	}

	db, err := sqlite.OpenRuleDatabase(rulePath)
	if err != nil {
		return err
	}
	defer db.Close()

	return db.Initialize(profiles, sqlite.BrokerSettings{
		ExeEnforcementMode:     mode,
		Baseline:               config.Baseline,
		CloseHelperPath:        config.CloseHelperPath,
		RestartObservationPipe: config.RestartObservationPipe,
	}, observation)
}

func migrateLegacyRules(profilePath, brokerPath, usagePath, rulePath string) error {
	file, err := os.Open(profilePath)
	if err != nil {
		return fmt.Errorf("open observer profiles: %w", err)
	}
	defer file.Close()

	base, err := observationservice.LoadRegistry(file)
	if err != nil {
		return fmt.Errorf("load observer profiles: %w", err)
	}

	config, err := loadLaunchBrokerConfig(brokerPath)
	if err != nil {
		return err
	}
	broker, err := buildLaunchBrokerRegistry(config)
	if err != nil {
		return err
	}

	stored, overrides, err := sqlite.ReadLegacyRules(usagePath)
	if err != nil {
		return err
	}
	active, err := control.PrepareRuleMigration(base, broker, stored, overrides)
	if err != nil {
		return err
	}

	if err := checkRuleDestination(rulePath, profilePath, brokerPath, usagePath); err != nil {
		return err
	}
	target, err := sqlite.OpenRuleDatabase(rulePath)
	if err != nil {
		return err
	}
	defer target.Close()

	return target.ImportProfiles(ruleProfiles(active))
}

// checkRuleDestination guards against overwriting an input through a file alias.
func checkRuleDestination(rulePath string, sourcePaths ...string) error {
	if destination, err := os.Stat(rulePath); err == nil {
		for _, path := range sourcePaths {
			source, err := os.Stat(path)
			if err != nil {
				return err
			}
			if os.SameFile(source, destination) {
				return fmt.Errorf("rule database destination is an input file: %q", path)
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect rule database destination: %w", err)
	}
	return nil
}

func ruleProfiles(registry *managedapps.Registry) []managedapps.ChildProfile {
	sids := registry.ChildSIDs()
	profiles := make([]managedapps.ChildProfile, 0, len(sids))
	for _, sid := range sids {
		profile, _ := registry.Profile(sid)
		profiles = append(profiles, profile)
	}
	return profiles
}

func runRuleMigrationCommand(
	args []string,
	migrate func(profiles, broker, usage, rules string) error,
) error {
	flags := flag.NewFlagSet("migrate-rules", flag.ContinueOnError)
	profiles := flags.String("profiles", "", "existing observation profile JSON")
	broker := flags.String("broker", "", "existing broker configuration JSON")
	usage := flags.String("usage-db", "", "existing SQLite usage database")
	rules := flags.String("rules-db", "", "destination SQLite rule database")

	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("migrate-rules does not accept positional arguments")
	}

	for _, arg := range []*string{profiles, broker, usage, rules} {
		if strings.TrimSpace(*arg) == "" {
			return errors.New("migrate-rules requires -profiles, -broker, -usage-db, and -rules-db")
		}
		absolute, err := filepath.Abs(*arg)
		if err != nil {
			return fmt.Errorf("resolve migration path %q: %w", *arg, err)
		}
		*arg = absolute
	}
	return migrate(*profiles, *broker, *usage, *rules)
}

func runRuleInitializationCommand(
	args []string,
	initialize func(profiles, broker, rules string) error,
) error {
	flags := flag.NewFlagSet("initialize-rules", flag.ContinueOnError)
	profiles := flags.String("profiles", "", "initial child profiles JSON")
	broker := flags.String("broker", "", "initial broker settings JSON")
	rules := flags.String("rules-db", "", "destination SQLite rule database")

	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("initialize-rules does not accept positional arguments")
	}
	for _, path := range []*string{profiles, broker, rules} {
		if strings.TrimSpace(*path) == "" {
			return errors.New("initialize-rules requires -profiles, -broker, and -rules-db")
		}
		absolute, err := filepath.Abs(*path)
		if err != nil {
			return fmt.Errorf("resolve initialization path %q: %w", *path, err)
		}
		*path = absolute
	}
	return initialize(*profiles, *broker, *rules)
}
