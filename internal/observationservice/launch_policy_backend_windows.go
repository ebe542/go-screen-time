package observationservice

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

const launchPolicyPathEnv = "GO_SCREEN_TIME_LAUNCH_POLICY_PATH"

type launchCommandRunner func(context.Context, string, []string, []string) ([]byte, error)

type windowsLaunchPolicyBackend struct {
	tempDir string
	run     launchCommandRunner
}

func newWindowsLaunchPolicyBackend(
	tempDir string,
	run launchCommandRunner,
) *windowsLaunchPolicyBackend {
	if run == nil {
		run = runWindowsLaunchCommand
	}
	return &windowsLaunchPolicyBackend{tempDir: tempDir, run: run}
}

func (b *windowsLaunchPolicyBackend) ReadLocal(ctx context.Context) ([]byte, error) {
	return b.runPowerShell(ctx, "Get-AppLockerPolicy -Local -Xml", nil)
}

func (b *windowsLaunchPolicyBackend) ReadEffective(ctx context.Context) ([]byte, error) {
	return b.runPowerShell(ctx, "Get-AppLockerPolicy -Effective -Xml", nil)
}

func (b *windowsLaunchPolicyBackend) WriteLocal(ctx context.Context, data []byte) (err error) {
	data, err = launchPolicyImportXML(data)
	if err != nil {
		return fmt.Errorf("prepare AppLocker import XML: %w", err)
	}
	file, err := os.CreateTemp(b.tempDir, "go-screen-time-launch-*.xml")
	if err != nil {
		return fmt.Errorf("create temporary launch policy: %w", err)
	}
	defer func() {
		if removeErr := os.Remove(file.Name()); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			err = errors.Join(err, fmt.Errorf("remove temporary launch policy: %w", removeErr))
		}
	}()

	_, writeErr := file.Write(data)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return fmt.Errorf("write temporary launch policy: %w", err)
	}

	_, err = b.runPowerShell(
		ctx,
		"Set-AppLockerPolicy -XmlPolicy $env:"+launchPolicyPathEnv+" -ErrorAction Stop",
		[]string{launchPolicyPathEnv + "=" + file.Name()},
	)
	return err
}

func (b *windowsLaunchPolicyBackend) Refresh(ctx context.Context) error {
	_, err := b.run(ctx, "gpupdate.exe", []string{"/target:computer", "/force", "/wait:30"}, nil)
	return err
}

func (b *windowsLaunchPolicyBackend) runPowerShell(
	ctx context.Context,
	command string,
	env []string,
) ([]byte, error) {
	const prefix = "$ErrorActionPreference = 'Stop'; [Console]::OutputEncoding = [System.Text.UTF8Encoding]::new($false); "
	return b.run(ctx, "powershell.exe", []string{
		"-NoProfile", "-NonInteractive", "-Command", prefix + command,
	}, env)
}

func runWindowsLaunchCommand(
	ctx context.Context,
	executable string,
	args, env []string,
) ([]byte, error) {
	systemDir, err := windows.GetSystemDirectory()
	if err != nil {
		return nil, fmt.Errorf("find Windows system directory: %w", err)
	}

	var path string
	switch executable {
	case "powershell.exe":
		path = filepath.Join(systemDir, "WindowsPowerShell", "v1.0", executable)
	case "gpupdate.exe":
		path = filepath.Join(systemDir, executable)
	default:
		return nil, fmt.Errorf("unexpected launch policy command %q", executable)
	}

	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = append(cmd.Environ(), env...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	output, err := cmd.Output()
	if err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" && executable == "gpupdate.exe" {
			detail = strings.TrimSpace(string(output))
		}
		if detail != "" {
			return nil, fmt.Errorf("%s: %w: %s", executable, err, detail)
		}
		return nil, fmt.Errorf("%s: %w", executable, err)
	}
	return bytes.TrimSpace(output), nil
}
func launchPolicyImportXML(data []byte) ([]byte, error) {
	decoder := xml.NewDecoder(bytes.NewReader(data))
	var output bytes.Buffer
	encoder := xml.NewEncoder(&output)

	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}

		if element, ok := token.(xml.StartElement); ok && element.Name.Local == "BinaryVersionRange" {
			for i := range element.Attr {
				attr := &element.Attr[i]
				if attr.Name.Local == "HighSection" && attr.Value == "*" {
					attr.Value = launchPolicyMaxVersion
				}
			}
			token = element
		}

		if err := encoder.EncodeToken(token); err != nil {
			return nil, err
		}
	}
	if err := encoder.Close(); err != nil {
		return nil, err
	}
	return output.Bytes(), nil
}
