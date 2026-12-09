package observationservice

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/ebe542/go-screen-time/internal/managedapps"
	"github.com/ebe542/go-screen-time/internal/observationpipe"
	"github.com/ebe542/go-screen-time/internal/tracking"
)

func TestRunWithParentPipeInstallsLaunchPolicyBeforeReadiness(t *testing.T) {
	const emptyPolicy = `<AppLockerPolicy Version="1" />`
	const childSID = "S-1-5-21-100-200-300-1200"
	const writer = `C:\School\writer.exe`
	const explorer = `%WINDIR%\explorer.exe`
	for _, tt := range []struct {
		name         string
		launch       bool
		refreshError error
		wantWrites   int
	}{
		{name: "normal console start"},
		{name: "launch control enabled", launch: true, wantWrites: 1},
		{name: "initial import fails", launch: true, refreshError: errors.New("test refresh failure"), wantWrites: 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			configPath := filepath.Join(dir, "profiles.json")
			config := fmt.Sprintf(`{"children":[{"sid":%q,"apps":[{"id":"writer","executable_paths":[%q]}]}]}`, childSID, writer)
			if err := os.WriteFile(configPath, []byte(config), 0o600); err != nil {
				t.Fatal(err)
			}
			backend := &testLaunchPolicyBackend{
				local: emptyPolicy, effective: emptyPolicy, firstRefreshErr: tt.refreshError,
			}
			var launch *launchControlOptions
			if tt.launch {
				launch = &launchControlOptions{
					baseline: []string{explorer}, backend: backend, interval: time.Second,
				}
			}

			pipeName := fmt.Sprintf(`\\.\pipe\go-screen-time-launch-start-%d-%d`, os.Getpid(), time.Now().UnixNano())
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			ready := false
			err := runWithParentPipe(ctx, configPath, filepath.Join(dir, "usage.db"), pipeName, pipeName+"-parent",
				time.UTC, nil, func() {
					ready = true
					if tt.launch && (!strings.Contains(backend.effective, `Type="Exe" EnforcementMode="Enabled"`) ||
						!strings.Contains(backend.effective, `Type="Appx" EnforcementMode="AuditOnly"`) ||
						!strings.Contains(backend.effective, writer) || !strings.Contains(backend.effective, explorer)) {
						t.Errorf("unexpected launch policy at readiness: %s", backend.effective)
					}
					cancel()
				}, launch)
			if tt.refreshError != nil {
				if ready || !errors.Is(err, tt.refreshError) || backend.effective != emptyPolicy {
					t.Errorf("ready = %t, error = %v, effective = %s, want import failure and restored policy", ready, err, backend.effective)
				}
			} else if !ready || !errors.Is(err, context.Canceled) {
				t.Errorf("ready = %t, error = %v, want readiness followed by cancellation", ready, err)
			}
			if len(backend.writes) != tt.wantWrites {
				t.Errorf("policy writes = %d, want %d", len(backend.writes), tt.wantWrites)
			}
		})
	}
}

func TestRunConsoleUsesWindowsConsoleIdentity(t *testing.T) {
	sid, sessionID := testWindowsIdentity(t)
	active := windows.WTSGetActiveConsoleSessionId()
	if active == 0xffffffff || sessionID != strconv.FormatUint(uint64(active), 10) {
		t.Skip("requires the active Windows console session")
	}

	const executable = `C:\School\writer.exe`
	dir := t.TempDir()
	configPath := filepath.Join(dir, "profiles.json")
	dbPath := filepath.Join(dir, "usage.db")
	config := fmt.Sprintf(`{
		"children": [{
			"sid": %q,
			"apps": [{"id": "writer", "executable_paths": [%q]}]
		}]
	}`, sid, executable)
	if err := os.WriteFile(configPath, []byte(config), 0600); err != nil {
		t.Fatalf("write profiles: %v", err)
	}

	pipeName := fmt.Sprintf(`\\.\pipe\go-screen-time-console-test-%d-%d`,
		os.Getpid(), time.Now().UnixNano())
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	reports := make(chan Report, 4)
	done := make(chan error, 1)
	ready := make(chan struct{})

	go func() {
		done <- RunWithReadiness(
			ctx, configPath, dbPath, pipeName, time.UTC,
			func(report Report) { reports <- report },
			func() { close(ready) },
		)
	}()

	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("service stopped before readiness: %v", err)
	case <-ctx.Done():
		t.Fatalf("wait for service readiness: %v", ctx.Err())
	}

	if _, err := os.Stat(dbPath); err != nil {
		t.Fatalf("service reported readiness before creating the database: %v", err)
	}

	sender, err := observationpipe.Dial(ctx, pipeName)
	if err != nil {
		t.Fatalf("connect to pipe after readiness: %v", err)
	}
	defer sender.Close()

	if err := sender.Send(ctx, tracking.Observation{
		SessionID:      sessionID,
		SID:            sid,
		ExecutablePath: executable,
		State:          tracking.ObservationForeground,
	}); err != nil {
		t.Fatalf("send observation: %v", err)
	}

	select {
	case report := <-reports:
		if report.Err != nil || report.Disconnected ||
			report.Decision != managedapps.AccessAllowed || report.Observation.At.IsZero() {
			t.Errorf("report = %+v, want allowed with service timestamp", report)
		}
	case err := <-done:
		t.Fatalf("console stopped before reporting a decision: %v", err)
	case <-ctx.Done():
		t.Fatalf("wait for access decision: %v", ctx.Err())
	}

	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("RunConsole error = %v, want context.Canceled", err)
		}
	case <-time.After(3 * time.Second):
		t.Error("console did not stop after cancellation")
	}
}

func TestRunConsoleRejectsInvalidConfigBeforeOpeningDatabase(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "profiles.json")
	dbPath := filepath.Join(dir, "usage.db")
	if err := os.WriteFile(configPath, []byte(`{"unknown": true}`), 0600); err != nil {
		t.Fatalf("write invalid profiles: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	ready := false
	err := RunWithReadiness(
		ctx, configPath, dbPath,
		`\\.\pipe\go-screen-time-invalid-config-test`, time.UTC, nil,
		func() { ready = true },
	)
	if ready {
		t.Error("service reported readiness for invalid profiles")
	}
	if err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("RunConsole error = %v, want a configuration error", err)
	}
	if _, err := os.Stat(dbPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("database should not be created for invalid profiles, stat error = %v", err)
	}
}
