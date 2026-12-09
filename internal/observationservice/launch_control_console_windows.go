package observationservice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func loadLaunchControlBaseline(reader io.Reader) ([]string, error) {
	decoder := json.NewDecoder(reader)
	var paths []string
	if err := decoder.Decode(&paths); err != nil {
		return nil, fmt.Errorf("decode launch baseline: %w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return nil, errors.New("expected a single launch baseline JSON array")
	}
	if len(paths) == 0 {
		return nil, errors.New("launch baseline requires at least one path")
	}

	for i, entry := range paths {
		entry = strings.ReplaceAll(strings.TrimSpace(entry), "/", `\`)
		if strings.ContainsAny(entry, "*?\"\x00") {
			return nil, fmt.Errorf("invalid launch baseline path %q", entry)
		}

		absolute := entry
		const windowsPrefix = `%WINDIR%\`
		if strings.HasPrefix(strings.ToUpper(entry), windowsPrefix) {
			absolute = `C:\Windows\` + entry[len(windowsPrefix):]
		}

		volume := filepath.VolumeName(absolute)
		if len(volume) != 2 || volume[1] != ':' || !filepath.IsAbs(absolute) ||
			strings.Contains(absolute, "%") {
			return nil, fmt.Errorf("launch baseline path must be absolute or start with %%WINDIR%%: %q", entry)
		}
		for _, part := range strings.Split(strings.TrimPrefix(absolute[len(volume):], `\`), `\`) {
			if part == "" || part == "." || part == ".." {
				return nil, fmt.Errorf("invalid launch baseline path component in %q", entry)
			}
		}
		paths[i] = entry
	}
	return paths, nil
}

func checkLaunchControlVM(ctx context.Context, backend *windowsLaunchPolicyBackend) error {
	const check = `$computer = Get-CimInstance Win32_ComputerSystem -ErrorAction Stop; ` +
		`$identity = [Security.Principal.WindowsIdentity]::GetCurrent(); ` +
		`$principal = [Security.Principal.WindowsPrincipal]::new($identity); ` +
		`$computer.Manufacturer -eq 'Microsoft Corporation' -and ` +
		`$computer.Model -eq 'Virtual Machine' -and ` +
		`$principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)`

	output, err := backend.runPowerShell(ctx, check, nil)
	if err != nil {
		return fmt.Errorf("check launch control environment: %w", err)
	}
	if strings.TrimSpace(string(output)) != "True" {
		return errors.New("launch control requires an elevated console in a Hyper-V guest")
	}
	return nil
}

// RunConsoleWithLaunchControl enables launch control for the Hyper-V console test.
func RunConsoleWithLaunchControl(
	ctx context.Context,
	configPath, dbPath, pipeName, baselinePath string,
	location *time.Location,
	report func(Report),
) error {
	file, err := os.Open(baselinePath)
	if err != nil {
		return fmt.Errorf("open launch baseline: %w", err)
	}
	baseline, loadErr := loadLaunchControlBaseline(file)
	if err := errors.Join(loadErr, file.Close()); err != nil {
		return fmt.Errorf("read launch baseline: %w", err)
	}

	backend := newWindowsLaunchPolicyBackend(os.TempDir(), nil)
	if err := checkLaunchControlVM(ctx, backend); err != nil {
		return err
	}
	return runWithParentPipe(ctx, configPath, dbPath, pipeName, pipeName+"-parent",
		location, report, nil, &launchControlOptions{
			baseline: baseline,
			backend:  backend,
			interval: 5 * time.Second,
		})
}
