package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"

	"github.com/ebe542/go-screen-time/internal/managedapps"
)

type launchBrokerConfig struct {
	ExeEnforcementMode string              `json:"exe_enforcement_mode"`
	Baseline           []string            `json:"baseline"`
	Children           []launchBrokerChild `json:"children"`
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
	configPath string,
	ready func(),
	serve func(context.Context, func(), func(map[string][]string) ([]byte, error)) error,
) error {
	if !filepath.IsAbs(configPath) {
		return errors.New("launch broker requires an absolute config path")
	}

	file, err := os.Open(configPath)
	if err != nil {
		return fmt.Errorf("open launch broker config: %w", err)
	}
	defer file.Close()

	var config launchBrokerConfig
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&config); err != nil {
		return fmt.Errorf("decode launch broker config: %w", err)
	}
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF {
		return errors.New("launch broker config must contain exactly one JSON document")
	}

	exeMode := config.ExeEnforcementMode
	switch exeMode {
	case "":
		exeMode = "AuditOnly"
	case "AuditOnly", "Enabled":
	default:
		return fmt.Errorf("invalid exe_enforcement_mode %q", exeMode)
	}

	profiles := make([]managedapps.ChildProfile, 0, len(config.Children))
	for _, child := range config.Children {
		sid, err := windows.StringToSid(child.SID)
		if err != nil || sid.String() != child.SID ||
			!strings.HasPrefix(child.SID, "S-1-5-21-") ||
			strings.Count(child.SID, "-") != 7 {
			return fmt.Errorf("invalid child account SID %q", child.SID)
		}

		profile := managedapps.ChildProfile{SID: child.SID}
		for _, app := range child.Apps {
			if len(app.ExecutablePaths) == 0 {
				return fmt.Errorf("app %q for child %q requires an executable path", app.ID, child.SID)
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
		return fmt.Errorf("load launch broker registry: %w", err)
	}
	if _, err := managedapps.BuildLaunchPolicyXML(registry, config.Baseline); err != nil {
		return fmt.Errorf("validate launch broker paths: %w", err)
	}

	return serve(ctx, ready, func(grants map[string][]string) ([]byte, error) {
		return managedapps.BuildGrantedLaunchPolicyXMLWithMode(registry, config.Baseline, grants, exeMode)
	})
}
