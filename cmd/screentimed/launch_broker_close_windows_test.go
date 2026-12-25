package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/ebe542/go-screen-time/internal/control"
	"github.com/ebe542/go-screen-time/internal/managedapps"
	"github.com/ebe542/go-screen-time/internal/observationpipe"
)

func TestRunLaunchPolicyBrokerConfiguresHelperHandlers(t *testing.T) {
	const child = "S-1-5-21-100-200-300-1001"
	const game = `C:\Games\game.exe`
	const pipe = `\\.\pipe\custom-observations`
	dir := t.TempDir()
	helper := filepath.Join(dir, "sessionhelper.exe")
	if err := os.WriteFile(helper, []byte("test helper"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, tt := range []struct {
		name        string
		path        string
		restartPipe string
		wantHandler bool
		wantRestart bool
		wantErr     bool
	}{
		{name: "disabled by default"},
		{name: "configured helper", path: helper, wantHandler: true},
		{name: "configured restart pipe", path: helper, restartPipe: pipe, wantHandler: true, wantRestart: true},
		{name: "restart without helper", restartPipe: pipe, wantErr: true},
		{name: "remote restart pipe", path: helper, restartPipe: `\\other-host\pipe\observations`, wantErr: true},
		{name: "empty restart pipe name", path: helper, restartPipe: `\\.\pipe\`, wantErr: true},
		{name: "relative path", path: "sessionhelper.exe", wantErr: true},
		{name: "missing file", path: filepath.Join(dir, "missing.exe"), wantErr: true},
		{name: "directory", path: dir, wantErr: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			config := map[string]any{
				"baseline": []string{`%WINDIR%\explorer.exe`},
				"children": []launchBrokerChild{{
					SID: child, Apps: []launchBrokerApp{{ID: "game", ExecutablePaths: []string{game}}},
				}},
			}
			if tt.path != "" {
				config["close_helper_path"] = tt.path
			}
			if tt.restartPipe != "" {
				config["restart_observation_pipe"] = tt.restartPipe
			}
			data, err := json.Marshal(config)
			if err != nil {
				t.Fatal(err)
			}
			configPath := filepath.Join(t.TempDir(), "broker.json")
			if err := os.WriteFile(configPath, data, 0o600); err != nil {
				t.Fatal(err)
			}

			serves, starts, restarts := 0, 0, 0
			err = runLaunchPolicyBroker(context.Background(), configPath, "", func() {},
				func(ctx context.Context, _ func(), _ func(map[string][]string, map[string]string) ([]byte, error),
					closeApps func(context.Context, observationpipe.HelperLossCloseRequest) error,
					restart func(context.Context, observationpipe.HelperRestartRequest) error,
					_ func(context.Context) ([]managedapps.ChildProfile, error),
					_ func(context.Context, control.AppLimitUpdate) (control.ChildRules, error),
					_ func(context.Context, control.ChildAppRuleCreate) (control.ChildRules, error),
					_ func(context.Context, control.ChildAppRuleEdit) (control.ChildRules, error),
					_ func(context.Context, control.ChildAppRuleDelete) (control.ChildRules, error),
					_ func(context.Context) (json.RawMessage, error),
				) error {
					serves++
					if (closeApps != nil) != tt.wantHandler {
						t.Errorf("close handler present = %t, want %t", closeApps != nil, tt.wantHandler)
					}
					if (restart != nil) != tt.wantRestart {
						t.Errorf("restart handler present = %t, want %t", restart != nil, tt.wantRestart)
					}
					if restart != nil {
						for _, invalid := range []observationpipe.HelperRestartRequest{
							{ChildSID: child + "0", SessionID: "12"},
							{ChildSID: child, SessionID: "0"},
						} {
							if err := restart(ctx, invalid); err == nil {
								t.Errorf("restart accepted invalid request %+v", invalid)
							}
						}
						if err := restart(ctx, observationpipe.HelperRestartRequest{ChildSID: child, SessionID: "12"}); err != nil {
							return err
						}
					}
					if closeApps == nil {
						return nil
					}
					return closeApps(ctx, observationpipe.HelperLossCloseRequest{
						ChildSID: child, SessionID: "12", AppIDs: []string{"game"},
					})
				},
				func(_ context.Context, exe, sid, session string, paths []string) error {
					starts++
					if exe != helper || sid != child || session != "12" || !slices.Equal(paths, []string{game}) {
						t.Errorf("start = (%q, %q, %q, %q), want the configured helper and enrolled game", exe, sid, session, paths)
					}
					return nil
				},
				func(_ context.Context, exe, sid, session, gotPipe string) error {
					restarts++
					if exe != helper || sid != child || session != "12" || gotPipe != pipe {
						t.Errorf("restart = (%q, %q, %q, %q), want configured helper, child session and local pipe", exe, sid, session, gotPipe)
					}
					return nil
				})
			if (err != nil) != tt.wantErr || (serves == 1) != !tt.wantErr ||
				(starts == 1) != tt.wantHandler || (restarts == 1) != tt.wantRestart || restarts > 1 {
				t.Errorf("error = %v, serves = %d, starts = %d, restarts = %d, want error = %t, close = %t, restart = %t",
					err, serves, starts, restarts, tt.wantErr, tt.wantHandler, tt.wantRestart)
			}
		})
	}
}

func TestStartHelperLossCloseInSessionVerifiesToken(t *testing.T) {
	const child = "S-1-5-21-100-200-300-1001"
	const otherChild = "S-1-5-21-100-200-300-1002"
	const exe = `C:\Program Files\GoScreenTime\sessionhelper.exe`
	const game = `C:\Games\game.exe`
	const gameUI = `C:\Games\game ui.exe`
	const token windows.Token = 123
	loggedOff := errors.New("test session has no user token")
	startErr := errors.New("test process start failed")

	for _, tt := range []struct {
		name         string
		tokenSID     string
		tokenSession uint32
		queryErr     error
		startErr     error
		wantStart    bool
		wantErr      bool
	}{
		{name: "matching account and session", tokenSID: child, tokenSession: 12, wantStart: true},
		{name: "logged off", queryErr: loggedOff, wantErr: true},
		{name: "different account", tokenSID: otherChild, tokenSession: 12, wantErr: true},
		{name: "different session", tokenSID: child, tokenSession: 13, wantErr: true},
		{name: "process start failure", tokenSID: child, tokenSession: 12, startErr: startErr, wantStart: true, wantErr: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			queries, starts, releases := 0, 0, 0
			err := startHelperLossCloseInSession(context.Background(), exe, child, 12, []string{game, gameUI},
				func(sessionID uint32) (helperLossSessionToken, error) {
					queries++
					if sessionID != 12 {
						t.Errorf("queried session = %d, want 12", sessionID)
					}
					if tt.queryErr != nil {
						return helperLossSessionToken{}, tt.queryErr
					}
					return helperLossSessionToken{
						token: token, sid: tt.tokenSID, sessionID: tt.tokenSession,
						release: func() { releases++ },
					}, nil
				},
				func(_ context.Context, gotToken windows.Token, gotExe string, args []string) error {
					starts++
					wantArgs := []string{"close-after-helper-loss", "-sid", child, "-session", "12", "-exe", game, "-exe", gameUI}
					if gotToken != token || gotExe != exe || !slices.Equal(args, wantArgs) || releases != 0 {
						t.Errorf("start = (%v, %q, %q), releases = %d, want verified token, helper and exact arguments before release",
							gotToken, gotExe, args, releases)
					}
					return tt.startErr
				})
			if (err != nil) != tt.wantErr || queries != 1 || (starts == 1) != tt.wantStart || starts > 1 {
				t.Errorf("error = %v, queries = %d, starts = %d, want error = %t and start = %t", err, queries, starts, tt.wantErr, tt.wantStart)
			}
			if releases > 1 || (releases == 1) != (tt.queryErr == nil) {
				t.Errorf("releases = %d, want one for every acquired token", releases)
			}
			if tt.queryErr != nil && !errors.Is(err, tt.queryErr) || tt.startErr != nil && !errors.Is(err, tt.startErr) {
				t.Errorf("error = %v, want the original query or process start error", err)
			}
		})
	}
}

func TestStartHelperRestartInSessionVerifiesToken(t *testing.T) {
	const child = "S-1-5-21-100-200-300-1001"
	const exe = `C:\Program Files\GoScreenTime\sessionhelper.exe`
	const pipe = `\\.\pipe\custom-observations`
	for _, tt := range []struct {
		name        string
		sid         string
		session     uint32
		wantStarted bool
	}{
		{name: "matching token", sid: child, session: 12, wantStarted: true},
		{name: "different account", sid: child + "0", session: 12},
		{name: "different session", sid: child, session: 13},
	} {
		t.Run(tt.name, func(t *testing.T) {
			starts, releases := 0, 0
			err := startHelperRestartInSession(context.Background(), exe, child, 12, pipe,
				func(sessionID uint32) (helperLossSessionToken, error) {
					if sessionID != 12 {
						t.Errorf("queried session = %d, want 12", sessionID)
					}
					return helperLossSessionToken{token: 123, sid: tt.sid, sessionID: tt.session,
						release: func() { releases++ }}, nil
				},
				func(_ context.Context, token windows.Token, path string, args []string) error {
					starts++
					if token != 123 || path != exe || !slices.Equal(args, []string{"-pipe", pipe, "-headless"}) || releases != 0 {
						t.Errorf("start = (%v, %q, %q), releases = %d", token, path, args, releases)
					}
					return nil
				})
			if (err == nil) != tt.wantStarted || (starts == 1) != tt.wantStarted || starts > 1 || releases != 1 {
				t.Errorf("error = %v, starts = %d, releases = %d, want start = %t and one release",
					err, starts, releases, tt.wantStarted)
			}
		})
	}
}

func TestCloseAppsAfterHelperLossUsesBrokerEnrollment(t *testing.T) {
	const child = "S-1-5-21-100-200-300-1001"
	const otherChild = "S-1-5-21-100-200-300-1002"
	const helper = `C:\Program Files\GoScreenTime\sessionhelper.exe`
	const game = `C:\Games\game.exe`
	const gameUI = `C:\Games\game-ui.exe`
	registry, err := managedapps.NewRegistry([]managedapps.ChildProfile{
		{SID: child, Apps: []managedapps.App{{ID: "game", ExecutablePaths: []string{game, gameUI}}}},
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, tt := range []struct {
		name    string
		sid     string
		session string
		apps    []string
		valid   bool
	}{
		{name: "known app", sid: child, session: "12", apps: []string{"game"}, valid: true},
		{name: "unknown child", sid: otherChild, session: "12", apps: []string{"game"}},
		{name: "mixed known and unknown apps", sid: child, session: "12", apps: []string{"game", "unknown"}},
		{name: "raw path is rejected", sid: child, session: "12", apps: []string{game}},
		{name: "missing session", sid: child, apps: []string{"game"}},
		{name: "service session", sid: child, session: "0", apps: []string{"game"}},
		{name: "missing apps", sid: child, session: "12"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			starts := 0
			err := closeAppsAfterHelperLoss(context.Background(), registry, helper, observationpipe.HelperLossCloseRequest{
				ChildSID: tt.sid, SessionID: tt.session, AppIDs: tt.apps,
			}, func(_ context.Context, exe, sid, session string, paths []string) error {
				starts++
				if exe != helper || sid != child || session != "12" || !slices.Equal(paths, []string{game, gameUI}) {
					t.Errorf("start = (%q, %q, %q, %q), want enrolled helper and both game paths", exe, sid, session, paths)
				}
				return nil
			})
			if (err == nil) != tt.valid || (starts == 1) != tt.valid || starts > 1 {
				t.Errorf("error = %v, starts = %d, want valid request = %t", err, starts, tt.valid)
			}
		})
	}
}
