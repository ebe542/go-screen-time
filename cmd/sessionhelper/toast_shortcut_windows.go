package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

type toastShortcut struct {
	Target    string
	Arguments string
	AppID     string
}

func ensureToastShortcut(
	path string,
	want toastShortcut,
	read func(string) (toastShortcut, error),
	write func(string, toastShortcut) error,
) error {
	current, err := read(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		// The shortcut needs to be created.
	case err != nil:
		return fmt.Errorf("read toast shortcut: %w", err)
	case strings.EqualFold(current.Target, want.Target) &&
		current.Arguments == want.Arguments && current.AppID == want.AppID:
		return nil
	}

	if err := write(path, want); err != nil {
		return fmt.Errorf("save toast shortcut: %w", err)
	}
	return nil
}

const toastAppID = "GoScreenTime.SessionHelper"

func planToastShortcut(
	executable, installed, programs, pipeName string,
) (string, toastShortcut, bool) {
	if pipeName == "" || !strings.EqualFold(filepath.Clean(executable), filepath.Clean(installed)) {
		return "", toastShortcut{}, false
	}
	return filepath.Join(programs, "Go Screen Time.lnk"), toastShortcut{
		Target:    installed,
		Arguments: "-pipe " + windows.EscapeArg(pipeName) + " -headless",
		AppID:     toastAppID,
	}, true
}

func setupInstalledToastShortcut(pipeName string) error {
	executable, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve helper executable: %w", err)
	}
	programFiles, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		return fmt.Errorf("resolve Program Files: %w", err)
	}
	programs, err := windows.KnownFolderPath(windows.FOLDERID_Programs, 0)
	if err != nil {
		return fmt.Errorf("resolve personal Start menu Programs folder: %w", err)
	}

	installed := filepath.Join(programFiles, "GoScreenTime", "sessionhelper.exe")
	path, shortcut, enabled := planToastShortcut(executable, installed, programs, pipeName)
	if !enabled {
		return nil
	}
	return ensureToastShortcut(path, shortcut, readNativeToastShortcut, writeNativeToastShortcut)
}
