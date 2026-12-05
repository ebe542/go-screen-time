package observationservice

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"

	"github.com/ebe542/go-screen-time/internal/control"
	"github.com/ebe542/go-screen-time/internal/observationpipe"
	"github.com/ebe542/go-screen-time/internal/policy"
	"github.com/ebe542/go-screen-time/internal/storage/sqlite"
	"github.com/ebe542/go-screen-time/internal/usage"
)

func TestRunWithParentPipeReturnsWeeklyUsageAndUpdatesChildRules(t *testing.T) {
	const password = "test parent password"
	const childID = "S-1-5-21-100-200-300-1200"
	const appID = "writer"
	const writerPath = `C:\School\writer.exe`
	verifier, err := control.HashParentPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	sid, _ := testWindowsIdentity(t)
	config := fmt.Sprintf(`{"children":[{"sid":%q,"daily_budget":{"weekday_minutes":30,"weekend_minutes":30},"apps":[
		{"id":%q,"executable_paths":[%q]},
		{"id":"game","executable_paths":["C:\\Games\\game.exe"],"policy":{"app_limit_minutes":10}}
	]}],"parents":{"allowed_sids":[%q],"password_verifier":%q}}`,
		childID, appID, writerPath, sid, verifier)
	configPath, dbPath, pipeName, parentPipeName := parentRuntimePaths(t, config)
	location := time.FixedZone("policy", 3600)
	first := time.Date(2026, time.December, 3, 0, 0, 0, 0, location)
	ledger, err := sqlite.Open(dbPath, location)
	if err != nil {
		t.Fatal(err)
	}
	start := first.Add(30 * time.Minute)
	recordErr := ledger.RecordAppUsageWithGrants(childID, appID, start, start.Add(3*time.Minute), policy.AppAccessPolicy{})
	overrideErr := ledger.SaveAppLimitOverride(childID, "game", 0)
	if err := errors.Join(recordErr, overrideErr, ledger.Close()); err != nil {
		t.Fatalf("seed usage database: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	ready := make(chan struct{})
	done := make(chan struct{})
	var runErr error
	go func() {
		defer close(done)
		runErr = RunWithParentPipe(ctx, configPath, dbPath, pipeName, parentPipeName,
			location, nil, func() { close(ready) })
	}()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("service did not stop after cancellation")
		}
	}()
	select {
	case <-ready:
	case <-done:
		t.Fatalf("service stopped before readiness: %v", runErr)
	case <-ctx.Done():
		t.Fatalf("wait for readiness: %v", ctx.Err())
	}

	// This test service runs inside the test process and has no SCM registration.
	conn, err := winio.DialPipeAccessImpLevel(ctx, parentPipeName,
		windows.GENERIC_READ|windows.FILE_WRITE_DATA, winio.PipeImpLevelIdentification)
	if err != nil {
		t.Fatalf("dial parent pipe: %v", err)
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		t.Fatalf("set parent pipe deadline: %v", err)
	}
	type response struct {
		Status string                  `json:"status"`
		Week   []usage.DatedDailyUsage `json:"week"`
		Rules  *control.ChildRules     `json:"rules"`
	}
	exchange := func(request any) response {
		t.Helper()
		payload, err := json.Marshal(request)
		if err != nil {
			t.Fatal(err)
		}
		var header [4]byte
		binary.LittleEndian.PutUint32(header[:], uint32(len(payload)))
		frame := append(header[:], payload...)
		if n, err := conn.Write(frame); err != nil || n != len(frame) {
			t.Fatalf("write request: %d bytes, %v", n, err)
		}
		if _, err := io.ReadFull(conn, header[:]); err != nil {
			t.Fatalf("read response header: %v", err)
		}
		size := binary.LittleEndian.Uint32(header[:])
		if size == 0 || size > 64*1024 {
			t.Fatalf("invalid response length %d", size)
		}
		payload = make([]byte, size)
		if _, err := io.ReadFull(conn, payload); err != nil {
			t.Fatalf("read response: %v", err)
		}
		var result response
		if err := json.Unmarshal(payload, &result); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		return result
	}
	readRules := map[string]string{"action": "child_rules", "child_id": childID}
	if got := exchange(readRules); got.Status != "login_required" || got.Rules != nil {
		t.Errorf("rules before login = %+v, want login required and no rules", got)
	}
	update := map[string]any{
		"action": "update_app_limit", "child_id": childID, "app_id": "game",
		"limit_minutes": 5, "expected_revision": "unknown",
	}
	if got := exchange(update); got.Status != "login_required" || got.Rules != nil {
		t.Errorf("update before login = %+v, want login required and no rules", got)
	}
	reset := map[string]string{
		"action": "reset_app_limit", "child_id": childID, "app_id": "game", "expected_revision": "unknown",
	}
	if got := exchange(reset); got.Status != "login_required" || got.Rules != nil {
		t.Errorf("reset before login = %+v, want login required and no rules", got)
	}
	if got := exchange(map[string]string{"action": "login", "password": password}); got.Status != "ok" {
		t.Fatalf("parent login returned %q", got.Status)
	}
	current := exchange(readRules)
	if current.Status != "ok" || current.Rules == nil || current.Rules.ChildID != childID || len(current.Rules.Apps) != 2 {
		t.Fatalf("child rules = %+v, want two configured apps", current)
	} else {
		writer, game := current.Rules.Apps[0], current.Rules.Apps[1]
		if writer.ID != appID || writer.Policy != nil || len(writer.ExecutablePaths) != 1 || writer.ExecutablePaths[0] != writerPath {
			t.Errorf("child app = %+v, want unrestricted writer at %q", writer, writerPath)
		}
		if game.ID != "game" || game.Policy == nil || game.Policy.AppLimitMinutes == nil || *game.Policy.AppLimitMinutes != 0 {
			t.Errorf("game policy = %+v, want the stored zero-minute override", game.Policy)
		}
	}
	update["expected_revision"] = current.Rules.Revision
	missingLimit := map[string]any{
		"action": "update_app_limit", "child_id": childID, "app_id": "game",
		"expected_revision": current.Rules.Revision,
	}
	if got := exchange(missingLimit); got.Status != "invalid_request" || got.Rules != nil {
		t.Errorf("update without a limit = %+v, want invalid request and no rules", got)
	}
	updated := exchange(update)
	if updated.Status != "ok" || updated.Rules == nil || updated.Rules.Revision == "" ||
		updated.Rules.Revision == current.Rules.Revision {
		t.Fatalf("update response = %+v, want updated rules and a new revision", updated)
	}
	if got := exchange(readRules); got.Status != "ok" || got.Rules == nil ||
		got.Rules.Revision != updated.Rules.Revision || len(got.Rules.Apps) != 2 ||
		got.Rules.Apps[1].Policy == nil || got.Rules.Apps[1].Policy.AppLimitMinutes == nil ||
		*got.Rules.Apps[1].Policy.AppLimitMinutes != 5 {
		t.Errorf("rules after update = %+v, want the new five-minute limit", got)
	}
	if got := exchange(update); got.Status != "rules_conflict" || got.Rules != nil {
		t.Errorf("stale update = %+v, want revision conflict and no rules", got)
	}
	reset["expected_revision"] = current.Rules.Revision
	if got := exchange(reset); got.Status != "rules_conflict" || got.Rules != nil {
		t.Errorf("stale reset = %+v, want revision conflict and no rules", got)
	}
	reset["expected_revision"] = updated.Rules.Revision
	resetResult := exchange(reset)
	if resetResult.Status != "ok" || resetResult.Rules == nil || resetResult.Rules.Revision == "" ||
		resetResult.Rules.Revision == updated.Rules.Revision {
		t.Errorf("reset response = %+v, want restored rules and a changed revision", resetResult)
	} else if got := exchange(readRules); got.Status != "ok" || got.Rules == nil ||
		got.Rules.Revision != resetResult.Rules.Revision || len(got.Rules.Apps) != 2 ||
		got.Rules.Apps[1].Policy == nil || got.Rules.Apps[1].Policy.AppLimitMinutes == nil ||
		*got.Rules.Apps[1].Policy.AppLimitMinutes != 10 {
		t.Errorf("rules after reset = %+v, want the ten-minute base limit", got)
	}
	if got := exchange(map[string]string{"action": "child_rules", "child_id": "unknown"}); got.Status != "child_not_found" || got.Rules != nil {
		t.Errorf("unknown child rules = %+v, want child not found and no rules", got)
	}
	got := exchange(map[string]string{"action": "weekly_usage", "child_id": childID, "start_date": "2026-12-03"})
	if got.Status != "ok" || len(got.Week) != 7 {
		t.Fatalf("weekly usage = %+v, want seven days", got)
	}
	if day := got.Week[0]; day.Date != "2026-12-03" || day.Actual != 3*time.Minute ||
		len(day.Apps) != 1 || day.Apps[0] != (usage.AppDailyUsage{AppID: appID, Actual: 3 * time.Minute}) {
		t.Errorf("first day = %+v, want 3m for writer", day)
	}
	if day := got.Week[1]; day.Date != "2026-12-04" || day.Actual != 0 || len(day.Apps) != 0 {
		t.Errorf("second day = %+v, want an empty day", day)
	}
}

func TestRunWithParentPipeLifecycle(t *testing.T) {
	verifier, err := control.HashParentPassword("test parent password")
	if err != nil {
		t.Fatal(err)
	}
	sid, _ := testWindowsIdentity(t)
	withParents := fmt.Sprintf(`{"children":[],"parents":{"allowed_sids":[%q],"password_verifier":%q}}`, sid, verifier)
	for _, tt := range []struct {
		name    string
		config  string
		parents bool
	}{
		{name: "without parents", config: `{"children":[]}`},
		{name: "with parents", config: withParents, parents: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			configPath, dbPath, pipeName, parentPipeName := parentRuntimePaths(t, tt.config)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			ready := make(chan struct{})
			done := make(chan error, 1)
			go func() {
				done <- RunWithParentPipe(ctx, configPath, dbPath, pipeName, parentPipeName,
					time.UTC, nil, func() { close(ready) })
			}()
			select {
			case <-ready:
			case err := <-done:
				t.Fatalf("service stopped before readiness: %v", err)
			case <-ctx.Done():
				t.Fatalf("wait for readiness: %v", ctx.Err())
			}

			observation, err := observationpipe.Dial(ctx, pipeName)
			if err != nil {
				t.Fatalf("dial observation pipe: %v", err)
			}
			defer observation.Close()
			var parent *observationpipe.Sender
			if tt.parents {
				parent, err = observationpipe.Dial(ctx, parentPipeName)
				if err != nil {
					t.Fatalf("dial parent pipe: %v", err)
				}
				defer parent.Close()
			} else {
				unused, err := observationpipe.Listen(parentPipeName)
				if err != nil {
					t.Fatalf("parent pipe name occupied without parent settings: %v", err)
				}
				_ = unused.Close()
			}

			cancel()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Errorf("service stopped with %v, want context.Canceled", err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("service did not stop after cancellation")
			}
			if parent != nil {
				readCtx, stop := context.WithTimeout(context.Background(), time.Second)
				defer stop()
				if _, err := parent.ReadDecision(readCtx); err == nil || errors.Is(err, context.DeadlineExceeded) {
					t.Errorf("parent pipe read after service stop = %v, want a closed connection", err)
				}
			}
		})
	}
}

func TestRunWithParentPipeDoesNotReportReadyWhenParentListenFails(t *testing.T) {
	verifier, err := control.HashParentPassword("test parent password")
	if err != nil {
		t.Fatal(err)
	}
	sid, _ := testWindowsIdentity(t)
	config := fmt.Sprintf(`{"children":[],"parents":{"allowed_sids":[%q],"password_verifier":%q}}`, sid, verifier)
	configPath, dbPath, pipeName, _ := parentRuntimePaths(t, config)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ready := false
	err = RunWithParentPipe(ctx, configPath, dbPath, pipeName, "invalid-pipe-name",
		time.UTC, nil, func() { ready = true })
	if ready || err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("ready = %t, error = %v, want parent pipe startup failure", ready, err)
	}
	listener, err := observationpipe.Listen(pipeName)
	if err != nil {
		t.Fatalf("observation pipe was not released after startup failure: %v", err)
	}
	_ = listener.Close()
}

func parentRuntimePaths(t *testing.T, config string) (string, string, string, string) {
	t.Helper()
	dir := t.TempDir()
	configPath := filepath.Join(dir, "profiles.json")
	if err := os.WriteFile(configPath, []byte(config), 0600); err != nil {
		t.Fatalf("write profiles: %v", err)
	}
	pipeName := fmt.Sprintf(`\\.\pipe\go-screen-time-runtime-test-%d-%d`, os.Getpid(), time.Now().UnixNano())
	return configPath, filepath.Join(dir, "usage.db"), pipeName, pipeName + "-parent"
}
