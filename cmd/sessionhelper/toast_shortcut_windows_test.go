package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPlanToastShortcutRequiresInstalledMonitoringHelper(t *testing.T) {
	const installed = `C:\Program Files\GoScreenTime\sessionhelper.exe`
	const programs = `C:\Users\child\AppData\Roaming\Microsoft\Windows\Start Menu\Programs`
	const pipe = `\\.\pipe\go-screen-time-observations`
	for _, tt := range []struct {
		name       string
		executable string
		pipeName   string
		wantArgs   string
	}{
		{name: "installed monitor", executable: installed, pipeName: pipe, wantArgs: `-pipe \\.\pipe\go-screen-time-observations -headless`},
		{name: "case-insensitive install path", executable: strings.ToUpper(installed), pipeName: pipe, wantArgs: `-pipe \\.\pipe\go-screen-time-observations -headless`},
		{name: "custom pipe with spaces", executable: installed, pipeName: `\\.\pipe\screen time`, wantArgs: `-pipe "\\.\pipe\screen time" -headless`},
		{name: "temporary diagnostic executable", executable: `C:\Temp\sessionhelper.exe`, pipeName: pipe},
		{name: "diagnostic mode without pipe", executable: installed},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path, shortcut, enabled := planToastShortcut(tt.executable, installed, programs, tt.pipeName)
			if tt.wantArgs == "" {
				if enabled || path != "" || shortcut != (toastShortcut{}) {
					t.Fatalf("plan = %q, %+v, enabled = %t, want no shortcut", path, shortcut, enabled)
				}
				return
			}
			want := toastShortcut{Target: installed, Arguments: tt.wantArgs, AppID: "GoScreenTime.SessionHelper"}
			if !enabled || path != filepath.Join(programs, "Go Screen Time.lnk") || shortcut != want {
				t.Fatalf("plan = %q, %+v, enabled = %t, want the installed helper shortcut %+v", path, shortcut, enabled, want)
			}
		})
	}
}

func TestNativeToastShortcutRoundTripsAndRepairs(t *testing.T) {
	target, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "Go Screen Time.lnk")
	if _, err := readNativeToastShortcut(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("read missing shortcut: %v, want file not found", err)
	}

	initial := toastShortcut{
		Target:    target,
		Arguments: `-pipe \\.\pipe\old-observations`,
		AppID:     "GoScreenTime.OldSessionHelper",
	}
	if err := writeNativeToastShortcut(path, initial); err != nil {
		t.Fatalf("create native shortcut: %v", err)
	}
	check := func(want toastShortcut) {
		t.Helper()
		got, err := readNativeToastShortcut(path)
		if err != nil {
			t.Fatalf("read shortcut: %v", err)
		}
		// Windows can expand an 8.3 path returned by os.Executable when reading the shortcut.
		gotFile, err := os.Stat(got.Target)
		if err != nil {
			t.Fatalf("stat shortcut target %q: %v", got.Target, err)
		}
		wantFile, err := os.Stat(want.Target)
		if err != nil {
			t.Fatalf("stat expected target %q: %v", want.Target, err)
		}
		if !os.SameFile(gotFile, wantFile) || got.Arguments != want.Arguments || got.AppID != want.AppID {
			t.Fatalf("read shortcut = %+v, want %+v", got, want)
		}
	}
	check(initial)

	want := toastShortcut{
		Target:    filepath.Join(os.Getenv("SystemRoot"), "explorer.exe"),
		Arguments: `-pipe \\.\pipe\go-screen-time-observations -headless`,
		AppID:     "GoScreenTime.SessionHelper",
	}
	if err := ensureToastShortcut(path, want, readNativeToastShortcut, writeNativeToastShortcut); err != nil {
		t.Fatalf("repair native shortcut: %v", err)
	}
	check(want)
}

func TestEnsureToastShortcutCreatesOrRepairsOnlyWhenNeeded(t *testing.T) {
	const path = `C:\Users\child\AppData\Roaming\Microsoft\Windows\Start Menu\Programs\Go Screen Time.lnk`
	want := toastShortcut{
		Target:    `C:\Program Files\GoScreenTime\sessionhelper.exe`,
		Arguments: `-pipe \\.\pipe\go-screen-time-observations -headless`,
		AppID:     "GoScreenTime.SessionHelper",
	}
	oldTarget := want
	oldTarget.Target = `C:\OldInstall\sessionhelper.exe`
	wrongAppID := want
	wrongAppID.AppID = "Unexpected.Helper"
	oldArguments := want
	oldArguments.Arguments = `-pipe \\.\pipe\old-observations`

	for _, tt := range []struct {
		name       string
		current    toastShortcut
		readErr    error
		writeErr   error
		wantErr    error
		wantWrites int
	}{
		{name: "missing", readErr: fs.ErrNotExist, wantWrites: 1},
		{name: "outdated target", current: oldTarget, wantWrites: 1},
		{name: "incorrect app ID", current: wrongAppID, wantWrites: 1},
		{name: "outdated arguments", current: oldArguments, wantWrites: 1},
		{name: "already correct", current: want},
		{name: "cannot read", readErr: fs.ErrPermission, wantErr: fs.ErrPermission},
		{name: "cannot save", readErr: fs.ErrNotExist, writeErr: fs.ErrPermission, wantErr: fs.ErrPermission, wantWrites: 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			reads, writes := 0, 0
			err := ensureToastShortcut(path, want,
				func(gotPath string) (toastShortcut, error) {
					reads++
					if gotPath != path {
						t.Errorf("read path = %q, want %q", gotPath, path)
					}
					return tt.current, tt.readErr
				},
				func(gotPath string, got toastShortcut) error {
					writes++
					if gotPath != path || got != want {
						t.Errorf("write shortcut at %q = %+v, want %+v at %q", gotPath, got, want, path)
					}
					return tt.writeErr
				},
			)
			if !errors.Is(err, tt.wantErr) || reads != 1 || writes != tt.wantWrites {
				t.Fatalf("error = %v, reads = %d, writes = %d, want error %v, one read and %d writes",
					err, reads, writes, tt.wantErr, tt.wantWrites)
			}
		})
	}
}
