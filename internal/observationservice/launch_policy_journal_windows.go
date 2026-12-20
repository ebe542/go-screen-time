package observationservice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// NewWindowsLaunchPolicyGrantHandler loads the journal and verifies Windows policy.
func NewWindowsLaunchPolicyGrantHandler(
	ctx context.Context,
	journalPath string,
	build func(map[string][]string, map[string]string) ([]byte, error),
) (func(context.Context, map[string][]string, map[string]string) error, error) {
	if !filepath.IsAbs(journalPath) {
		return nil, errors.New("launch broker requires an absolute journal path")
	}
	backend := newWindowsLaunchPolicyBackend(filepath.Dir(journalPath), nil)
	return newLaunchPolicyGrantHandler(ctx, backend, journalPath, build)
}

func newLaunchPolicyGrantHandler(
	ctx context.Context,
	backend launchPolicyBackend,
	journalPath string,
	build func(map[string][]string, map[string]string) ([]byte, error),
) (func(context.Context, map[string][]string, map[string]string) error, error) {
	record, err := loadLaunchPolicyJournal(journalPath)
	if err != nil {
		return nil, err
	}

	state, err := newLaunchPolicyState(ctx, backend, record, func(record launchPolicyRecord) error {
		return saveLaunchPolicyJournal(journalPath, record)
	})
	if err != nil {
		return nil, fmt.Errorf("initialize launch policy state: %w", err)
	}

	return func(ctx context.Context, grants map[string][]string, revisions map[string]string) error {
		candidate, err := build(grants, revisions)
		if err != nil {
			return fmt.Errorf("build launch policy from grants: %w", err)
		}
		return state.apply(ctx, candidate)
	}, nil
}

func loadLaunchPolicyJournal(path string) (launchPolicyRecord, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return launchPolicyRecord{}, nil
	}
	if err != nil {
		return launchPolicyRecord{}, fmt.Errorf("read launch policy journal: %w", err)
	}

	var record launchPolicyRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return launchPolicyRecord{}, fmt.Errorf("decode launch policy journal: %w", err)
	}
	if err := validateLaunchPolicyRecord(record); err != nil {
		return launchPolicyRecord{}, err
	}
	return record, nil
}

func validateLaunchPolicyRecord(record launchPolicyRecord) error {
	if _, err := launchPolicyKey([]byte(record.Confirmed)); err != nil {
		return fmt.Errorf("invalid confirmed policy in launch policy journal: %w", err)
	}
	if record.Pending != "" {
		if _, err := launchPolicyKey([]byte(record.Pending)); err != nil {
			return fmt.Errorf("invalid pending policy in launch policy journal: %w", err)
		}
	}
	return nil
}

func saveLaunchPolicyJournal(path string, record launchPolicyRecord) error {
	return saveLaunchPolicyJournalWithReplace(path, record, func(source, destination string) error {
		from, err := windows.UTF16PtrFromString(source)
		if err != nil {
			return err
		}
		to, err := windows.UTF16PtrFromString(destination)
		if err != nil {
			return err
		}
		return windows.MoveFileEx(from, to, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
	})
}

func saveLaunchPolicyJournalWithReplace(
	path string,
	record launchPolicyRecord,
	replace func(source, destination string) error,
) error {
	if err := validateLaunchPolicyRecord(record); err != nil {
		return err
	}

	file, err := os.CreateTemp(filepath.Dir(path), ".launch-policy-*.tmp")
	if err != nil {
		return fmt.Errorf("create temporary launch policy journal: %w", err)
	}
	tempPath := file.Name()
	defer os.Remove(tempPath)
	defer file.Close()

	if err := json.NewEncoder(file).Encode(record); err != nil {
		return fmt.Errorf("write temporary launch policy journal: %w", err)
	}
	if err := file.Sync(); err != nil {
		return fmt.Errorf("sync temporary launch policy journal: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close temporary launch policy journal: %w", err)
	}
	if err := replace(tempPath, path); err != nil {
		return fmt.Errorf("replace launch policy journal: %w", err)
	}
	return nil
}
