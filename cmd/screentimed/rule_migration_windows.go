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

	// Protect the source files even if the destination uses a different path to one of them.
	if destination, err := os.Stat(rulePath); err == nil {
		for _, path := range []string{profilePath, brokerPath, usagePath} {
			source, err := os.Stat(path)
			if err != nil {
				return err
			}
			if os.SameFile(source, destination) {
				return fmt.Errorf("rule database destination is a migration source: %q", path)
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect rule database destination: %w", err)
	}

	var profiles []managedapps.ChildProfile
	for _, sid := range active.ChildSIDs() {
		profile, _ := active.Profile(sid)
		profiles = append(profiles, profile)
	}

	target, err := sqlite.OpenRuleDatabase(rulePath)
	if err != nil {
		return err
	}
	defer target.Close()

	return target.ImportProfiles(profiles)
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
