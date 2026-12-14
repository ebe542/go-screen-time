package observationservice

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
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
	storedErr := ledger.InsertAppRule(policy.StoredAppRule{
		ChildID: childID, AppID: "stored-game",
		Definition: `{"id":"stored-game","executable_paths":["C:\\Games\\stored.exe"],"policy":{"weekday_windows":[{"start":"14:00","end":"24:00"}],"app_limit_minutes":12}}`,
	})
	storedOverrideErr := ledger.SaveAppLimitOverride(childID, "stored-game", 7*time.Minute)
	if err := errors.Join(recordErr, overrideErr, storedErr, storedOverrideErr, ledger.Close()); err != nil {
		t.Fatalf("seed usage database: %v", err)
	}

	connect := func() (net.Conn, func()) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		ready := make(chan struct{})
		done := make(chan struct{})
		var runErr error
		go func() {
			defer close(done)
			runErr = RunWithParentPipe(ctx, configPath, dbPath, pipeName, parentPipeName,
				location, nil, func() { close(ready) })
		}()
		var conn net.Conn
		stopped := false
		stop := func() {
			t.Helper()
			if stopped {
				return
			}
			stopped = true
			cancel()
			if conn != nil {
				_ = conn.Close()
			}
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("service did not stop after cancellation")
			}
		}
		t.Cleanup(stop)
		select {
		case <-ready:
		case <-done:
			t.Fatalf("service stopped before readiness: %v", runErr)
		case <-ctx.Done():
			t.Fatalf("wait for readiness: %v", ctx.Err())
		}

		// This test service runs inside the test process and has no SCM registration.
		var dialErr error
		conn, dialErr = winio.DialPipeAccessImpLevel(ctx, parentPipeName,
			windows.GENERIC_READ|windows.FILE_WRITE_DATA, winio.PipeImpLevelIdentification)
		if dialErr != nil {
			t.Fatalf("dial parent pipe: %v", dialErr)
		}
		deadline, _ := ctx.Deadline()
		if err := conn.SetDeadline(deadline); err != nil {
			t.Fatalf("set parent pipe deadline: %v", err)
		}
		return conn, stop
	}
	conn, stop := connect()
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
	create := map[string]any{
		"action": "create_child_app_rule", "child_id": childID, "expected_revision": "unknown",
		"app": control.AppRuleInput{ID: "z-new", ExecutablePaths: []string{`C:\Games\new.exe`}},
	}
	if got := exchange(create); got.Status != "login_required" || got.Rules != nil {
		t.Errorf("create before login = %+v, want login required and no rules", got)
	}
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
	if current.Status != "ok" || current.Rules == nil || current.Rules.ChildID != childID || len(current.Rules.Apps) != 3 {
		t.Fatalf("child rules = %+v, want the two base apps and one stored app", current)
	} else {
		writer, game, stored := current.Rules.Apps[0], current.Rules.Apps[1], current.Rules.Apps[2]
		if writer.ID != appID || writer.Policy != nil || len(writer.ExecutablePaths) != 1 || writer.ExecutablePaths[0] != writerPath {
			t.Errorf("child app = %+v, want unrestricted writer at %q", writer, writerPath)
		}
		if game.ID != "game" || game.Policy == nil || game.Policy.AppLimitMinutes == nil || *game.Policy.AppLimitMinutes != 0 {
			t.Errorf("game policy = %+v, want the stored zero-minute override", game.Policy)
		}
		if stored.ID != "stored-game" || len(stored.ExecutablePaths) != 1 || stored.ExecutablePaths[0] != `C:\Games\stored.exe` ||
			stored.Policy == nil || stored.Policy.AppLimitMinutes == nil || *stored.Policy.AppLimitMinutes != 7 ||
			len(stored.Policy.WeekdayWindows) != 1 || stored.Policy.WeekdayWindows[0].End != "24:00" {
			t.Errorf("stored app = %+v, want its saved path and window with the seven-minute override", stored)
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
		got.Rules.Revision != updated.Rules.Revision || len(got.Rules.Apps) != 3 ||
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
		got.Rules.Revision != resetResult.Rules.Revision || len(got.Rules.Apps) != 3 ||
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

	beforeCreate := exchange(readRules)
	if beforeCreate.Status != "ok" || beforeCreate.Rules == nil || beforeCreate.Rules.Revision == "" {
		t.Fatalf("rules before creating an app = %+v, want a current revision", beforeCreate)
	}
	create["expected_revision"] = beforeCreate.Rules.Revision
	created := exchange(create)
	if created.Status != "ok" || created.Rules == nil || created.Rules.Revision == "" ||
		created.Rules.Revision == beforeCreate.Rules.Revision {
		t.Fatalf("create response = %+v, want the new app and revision", created)
	}
	if got := exchange(readRules); got.Status != "ok" || got.Rules == nil ||
		got.Rules.Revision != created.Rules.Revision || len(got.Rules.Apps) != 4 {
		t.Errorf("rules after create = %+v, want the four apps and the updated revision", got)
	} else if app := got.Rules.Apps[3]; app.ID != "z-new" || app.Policy != nil || len(app.ExecutablePaths) != 1 ||
		app.ExecutablePaths[0] != `C:\Games\new.exe` {
		t.Errorf("new app = %+v, want the unrestricted z-new rule", app)
	}
	create["app"] = control.AppRuleInput{ID: "a-new", ExecutablePaths: []string{`C:\Games\another.exe`}}
	if got := exchange(create); got.Status != "rules_conflict" || got.Rules != nil {
		t.Errorf("stale create = %+v, want revision conflict and no rules", got)
	}
	create["expected_revision"] = created.Rules.Revision
	second := exchange(create)
	if second.Status != "ok" || second.Rules == nil || len(second.Rules.Apps) != 5 ||
		second.Rules.Apps[3].ID != "z-new" || second.Rules.Apps[4].ID != "a-new" {
		t.Fatalf("second create = %+v, want z-new before a-new", second)
	}

	stop()
	conn, stop = connect()
	remove := map[string]string{
		"action": "delete_child_app_rule", "child_id": childID, "app_id": "z-new",
		"expected_revision": second.Rules.Revision,
	}
	if got := exchange(remove); got.Status != "login_required" || got.Rules != nil {
		t.Errorf("delete before login = %+v, want login required and no rules", got)
	}
	const editedPath = `C:\Games\edited.exe`
	limit := int64(8)
	edit := map[string]any{
		"action": "edit_child_app_rule", "child_id": childID, "expected_revision": second.Rules.Revision,
		"app": control.AppRuleInput{ID: "a-new", ExecutablePaths: []string{editedPath}, Policy: &control.AppTimePolicyInput{
			WeekdayWindows: []control.ChildUsageWindow{{Start: "15:00", End: "19:00"}}, AppLimitMinutes: &limit,
		}},
	}
	if got := exchange(edit); got.Status != "login_required" || got.Rules != nil {
		t.Errorf("edit before login = %+v, want login required and no rules", got)
	}
	if got := exchange(map[string]any{"action": "grant_bonus", "child_id": childID, "minutes": 99}); got.Status != "login_required" {
		t.Errorf("bonus before login = %+v, want login required", got)
	}
	if got := exchange(map[string]string{"action": "login", "password": password}); got.Status != "ok" {
		t.Fatalf("parent login after restart returned %q", got.Status)
	}
	if got := exchange(readRules); got.Status != "ok" || got.Rules == nil || len(got.Rules.Apps) != 5 ||
		got.Rules.Apps[3].ID != "z-new" || got.Rules.Apps[4].ID != "a-new" || got.Rules.Revision != second.Rules.Revision {
		t.Errorf("rules after restart = %+v (%+v), want creation order and revision %q",
			got, got.Rules, second.Rules.Revision)
	}
	remove["expected_revision"] = created.Rules.Revision
	if got := exchange(remove); got.Status != "rules_conflict" || got.Rules != nil {
		t.Errorf("stale delete = %+v, want revision conflict and no rules", got)
	}
	remove["expected_revision"] = second.Rules.Revision
	removed := exchange(remove)
	if removed.Status != "ok" || removed.Rules == nil || len(removed.Rules.Apps) != 4 ||
		removed.Rules.Apps[3].ID != "a-new" || removed.Rules.Revision == "" ||
		removed.Rules.Revision == second.Rules.Revision {
		t.Fatalf("delete response = %+v (%+v), want rules without z-new and a new revision", removed, removed.Rules)
	}
	if got := exchange(edit); got.Status != "rules_conflict" || got.Rules != nil {
		t.Errorf("stale edit = %+v, want revision conflict and no rules", got)
	}
	edit["expected_revision"] = removed.Rules.Revision
	edited := exchange(edit)
	if edited.Status != "ok" || edited.Rules == nil || len(edited.Rules.Apps) != 4 ||
		edited.Rules.Revision == "" || edited.Rules.Revision == removed.Rules.Revision {
		t.Fatalf("edit response = %+v (%+v), want updated rules and a new revision", edited, edited.Rules)
	}
	if got := exchange(map[string]any{"action": "grant_bonus", "child_id": childID, "minutes": 3}); got.Status != "ok" {
		t.Errorf("shared bonus = %+v, want ok", got)
	}
	if got := exchange(map[string]any{"action": "grant_bonus", "child_id": childID, "app_id": "a-new", "minutes": 2}); got.Status != "ok" {
		t.Errorf("app bonus = %+v, want ok", got)
	}
	grantCheckAt := time.Now().In(location)

	stop()
	conn, _ = connect()
	if got := exchange(map[string]string{"action": "login", "password": password}); got.Status != "ok" {
		t.Fatalf("parent login after deletion and restart returned %q", got.Status)
	}
	if got := exchange(readRules); got.Status != "ok" || got.Rules == nil || len(got.Rules.Apps) != 4 ||
		got.Rules.Apps[3].ID != "a-new" || got.Rules.Revision != edited.Rules.Revision {
		t.Errorf("rules after editing and restart = %+v (%+v), want the remaining apps and revision %q",
			got, got.Rules, edited.Rules.Revision)
	} else if app := got.Rules.Apps[3]; len(app.ExecutablePaths) != 1 || app.ExecutablePaths[0] != editedPath ||
		app.Policy == nil || app.Policy.AppLimitMinutes == nil || *app.Policy.AppLimitMinutes != limit ||
		len(app.Policy.WeekdayWindows) != 1 || app.Policy.WeekdayWindows[0] != (control.ChildUsageWindow{Start: "15:00", End: "19:00"}) {
		t.Errorf("edited app after restart = %+v, want the replacement path, eight-minute limit and weekday window", app)
	}
	reopened, err := sqlite.Open(dbPath, location)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	// Include the preceding policy day if a grant crossed midnight during the test.
	midnight := time.Date(grantCheckAt.Year(), grantCheckAt.Month(), grantCheckAt.Day(), 0, 0, 0, 0, location)
	var shared, app time.Duration
	for _, at := range []time.Time{midnight.Add(-time.Nanosecond), grantCheckAt} {
		bonuses, err := reopened.BonusesFor(childID, "a-new", at)
		if err != nil {
			t.Fatalf("read bonus time after restart: %v", err)
		}
		shared += bonuses.Shared.Granted
		app += bonuses.App.Granted
	}
	if shared != 3*time.Minute || app != 2*time.Minute {
		t.Errorf("bonuses after restart = shared %s, app %s, want shared 3m and app 2m", shared, app)
	}
}

func TestRunWithParentPipeRejectsStoredAppConflicts(t *testing.T) {
	const childID = "S-1-5-21-100-200-300-1200"
	config := fmt.Sprintf(`{"children":[{"sid":%q,"apps":[{"id":"writer","executable_paths":["C:\\School\\writer.exe"]}]}]}`, childID)
	for _, tt := range []struct {
		name    string
		appID   string
		path    string
		wantErr string
	}{
		{name: "duplicate ID", appID: "writer", path: `C:\Games\game.exe`, wantErr: "duplicate app ID"},
		{name: "duplicate path", appID: "stored", path: `c:\SCHOOL\writer.exe`, wantErr: "assigned to apps"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			configPath, dbPath, pipeName, parentPipeName := parentRuntimePaths(t, config)
			ledger, err := sqlite.Open(dbPath, time.UTC)
			if err != nil {
				t.Fatal(err)
			}
			insertErr := ledger.InsertAppRule(policy.StoredAppRule{
				ChildID: childID, AppID: tt.appID,
				Definition: fmt.Sprintf(`{"id":%q,"executable_paths":[%q]}`, tt.appID, tt.path),
			})
			if err := errors.Join(insertErr, ledger.Close()); err != nil {
				t.Fatalf("seed stored app: %v", err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			ready := false
			err = RunWithParentPipe(ctx, configPath, dbPath, pipeName, parentPipeName, time.UTC, nil, func() { ready = true })
			if ready || err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("ready = %t, startup error = %v, want %q", ready, err, tt.wantErr)
			}
		})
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
				stack := make([]byte, 64<<10)
				n := runtime.Stack(stack, true)
				t.Fatalf("service did not stop after cancellation\n%s", stack[:n])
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
