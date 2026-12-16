package observationservice

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/ebe542/go-screen-time/internal/control"
	"github.com/ebe542/go-screen-time/internal/managedapps"
	"github.com/ebe542/go-screen-time/internal/observationpipe"
	"github.com/ebe542/go-screen-time/internal/policy"
	"github.com/ebe542/go-screen-time/internal/storage/sqlite"
	"github.com/ebe542/go-screen-time/internal/tracking"
)

func TestServeAnswersObservationsDuringInitialAndLaterLaunchGrantSends(t *testing.T) {
	sid, sessionID := testWindowsIdentity(t)
	const executable = `C:\Games\Example\game.exe`
	start := time.Date(2026, time.November, 27, 15, 0, 0, 0, time.UTC)
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "usage.db"), time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	controller, err := control.NewController(testServiceRegistry(t, sid, executable), store, 15*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf(`\\.\pipe\go-screen-time-slow-import-%d-%d`, os.Getpid(), time.Now().UnixNano())
	listener, err := observationpipe.Listen(name)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ticks := make(chan time.Time)
	initialImport := make(chan struct{})
	finishInitial := make(chan struct{})
	slowImport := make(chan struct{})
	var clock atomic.Int64
	clock.Store(start.UnixNano())
	updater := newLaunchGrantUpdater(
		func(at time.Time) (map[string][]string, error) {
			if at.Equal(start) {
				return map[string][]string{sid: {"game"}}, nil
			}
			return map[string][]string{sid: {}}, nil
		},
		func(ctx context.Context, grants map[string][]string) error {
			ids, ok := grants[sid]
			if len(grants) != 1 || !ok || ids == nil {
				t.Errorf("sent grants = %#v, want an explicit list for %s", grants, sid)
			}
			if len(ids) == 1 && ids[0] == "game" {
				close(initialImport)
				select {
				case <-finishInitial:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			close(slowImport)
			<-ctx.Done()
			return ctx.Err()
		},
	)
	done := make(chan error, 1)
	go func() {
		done <- serveWithLaunchPolicy(ctx, listener, control.NewObservationIntake(controller),
			func() (string, error) { return sessionID, nil },
			func() time.Time { return time.Unix(0, clock.Load()).UTC() },
			nil, nil, updater, ticks)
	}()
	defer func() {
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Errorf("service stopped with %v, want context cancellation", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("service did not stop after cancellation")
		}
	}()
	select {
	case <-initialImport:
	case <-ctx.Done():
		t.Fatal("initial launch policy import did not start")
	}
	sender, err := observationpipe.Dial(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	defer sender.Close()
	observe := func() {
		t.Helper()
		exchangeCtx, stop := context.WithTimeout(ctx, 2*time.Second)
		defer stop()
		observation := tracking.Observation{
			SessionID: sessionID, SID: sid, ExecutablePath: executable, State: tracking.ObservationForeground,
		}
		if err := sender.Send(exchangeCtx, observation); err != nil {
			t.Fatalf("send foreground observation: %v", err)
		}
		decision, err := sender.ReadDecision(exchangeCtx)
		if err != nil || decision.Access != managedapps.AccessAllowed {
			t.Fatalf("foreground reply = %+v, error = %v, want allowed", decision, err)
		}
	}
	observe()
	close(finishInitial)
	at := start.Add(time.Second)
	clock.Store(at.UnixNano())
	select {
	case ticks <- at:
	case <-ctx.Done():
		t.Fatal("service did not receive a policy tick")
	}
	select {
	case <-slowImport:
	case <-ctx.Done():
		t.Fatal("slow launch policy import did not start")
	}
	observe()
}

func TestServeUpdatesLaunchGrantsWhenHelperConnectsAndDisconnects(t *testing.T) {
	sid, sessionID := testWindowsIdentity(t)
	const executable = `C:\Games\Example\game.exe`
	start := time.Date(2026, time.November, 27, 15, 0, 0, 0, time.UTC)

	registry := testServiceRegistry(t, sid, executable)
	profile, ok := registry.Profile(sid)
	if !ok {
		t.Fatal("test profile is missing")
	}
	profile.Apps = append(profile.Apps, managedapps.App{
		ID: "writer", ExecutablePaths: []string{`C:\School\writer.exe`},
	})
	registry, err := registry.WithChildProfile(profile)
	if err != nil {
		t.Fatal(err)
	}
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "usage.db"), time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	controller, err := control.NewController(registry, store, 15*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	intake := control.NewObservationIntake(controller)

	name := fmt.Sprintf(`\\.\pipe\go-screen-time-helper-grants-%d-%d`, os.Getpid(), time.Now().UnixNano())
	listener, err := observationpipe.Listen(name)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	sent := make(chan map[string][]string, 4)
	closeRequests := make(chan control.ObservationConnection, 1)
	restartRequests := make(chan control.ObservationConnection, 4)
	reports := make(chan Report, 4)
	restartErr := errors.New("test helper restart failed")
	var restartCalls atomic.Int32
	type testCloseTimer struct {
		delay   time.Duration
		fired   chan time.Time
		stopped chan struct{}
	}
	timers := make(chan testCloseTimer, 4)
	var clock atomic.Int64
	clock.Store(start.UnixNano())
	updater := newMonitoredLaunchGrantUpdater(intake, controller.BuildMonitoredLaunchGrants,
		func(_ context.Context, grants map[string][]string) error {
			sent <- grants
			return nil
		})
	done := make(chan error, 1)
	go func() {
		done <- serveWithLaunchPolicyAndHelperLoss(ctx, listener, intake,
			func() (string, error) { return sessionID, nil },
			func() time.Time { return time.Unix(0, clock.Load()).UTC() },
			func(report Report) {
				if report.ConnectionID == 0 && report.Err != nil {
					reports <- report
				}
			}, nil, updater, nil,
			func(ctx context.Context, lost control.ObservationConnection) error {
				select {
				case closeRequests <- lost:
				case <-ctx.Done():
					return ctx.Err()
				}
				<-ctx.Done()
				return ctx.Err()
			}, func(delay time.Duration) (<-chan time.Time, func()) {
				timer := testCloseTimer{delay: delay, fired: make(chan time.Time, 1), stopped: make(chan struct{})}
				timers <- timer
				return timer.fired, func() { close(timer.stopped) }
			}, func(ctx context.Context, lost control.ObservationConnection) error {
				attempt := restartCalls.Add(1)
				select {
				case restartRequests <- lost:
				case <-ctx.Done():
					return ctx.Err()
				}
				if attempt == 1 {
					return restartErr
				}
				return nil
			})
	}()
	defer func() {
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Errorf("service stopped with %v, want context cancellation", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("service did not stop after cancellation")
		}
	}()

	assertGrants := func(want ...string) {
		t.Helper()
		stepCtx, stop := context.WithTimeout(ctx, 2*time.Second)
		defer stop()
		select {
		case grants := <-sent:
			if len(grants) != 1 || !slices.Equal(grants[sid], want) {
				t.Fatalf("sent grants = %#v, want %q for %s", grants, want, sid)
			}
		case <-stepCtx.Done():
			t.Fatalf("did not send %q without a policy tick: %v", want, stepCtx.Err())
		}
	}

	assertGrants("writer")
	sender, err := observationpipe.Dial(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	defer sender.Close()
	if err := sender.Send(ctx, tracking.Observation{
		SessionID: sessionID, SID: sid, ExecutablePath: executable, State: tracking.ObservationForeground,
	}); err != nil {
		t.Fatal(err)
	}
	decision, err := sender.ReadDecision(ctx)
	if err != nil || decision.Access != managedapps.AccessAllowed {
		t.Fatalf("foreground reply = %+v, error = %v, want allowed", decision, err)
	}
	assertGrants("game", "writer")
	if err := sender.Close(); err != nil {
		t.Fatal(err)
	}
	assertGrants("writer")

	waitForRestart := func() control.ObservationConnection {
		t.Helper()
		select {
		case lost := <-restartRequests:
			if lost.ID == 0 || lost.SID != sid || lost.SessionID != sessionID {
				t.Errorf("restart request = %+v, want the disconnected child session", lost)
			}
			return lost
		case <-ctx.Done():
			t.Fatal("service did not request a restart before the close deadline")
			return control.ObservationConnection{}
		}
	}
	firstLost := waitForRestart()
	select {
	case report := <-reports:
		if !errors.Is(report.Err, restartErr) {
			t.Errorf("restart report = %+v, want %v", report, restartErr)
		}
	case <-ctx.Done():
		t.Fatal("service did not report the failed restart")
	}

	waitForCloseTimer := func() testCloseTimer {
		t.Helper()
		select {
		case timer := <-timers:
			if timer.delay != 5*time.Second {
				t.Errorf("close timer delay = %v, want 5s", timer.delay)
			}
			return timer
		case <-ctx.Done():
			t.Fatal("service did not start a helper-loss timer")
			return testCloseTimer{}
		}
	}
	firstTimer := waitForCloseTimer()
	deadline := start.Add(5 * time.Second)
	clock.Store(deadline.UnixNano())
	firstTimer.fired <- deadline
	select {
	case lost := <-closeRequests:
		if lost != firstLost {
			t.Errorf("close request = %+v, want the disconnected child session", lost)
		}
	case <-ctx.Done():
		t.Fatal("service did not dispatch the due close request")
	}

	replacement, err := observationpipe.Dial(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	defer replacement.Close()
	exchangeCtx, stop := context.WithTimeout(ctx, 2*time.Second)
	defer stop()
	if err := replacement.Send(exchangeCtx, tracking.Observation{
		SessionID: sessionID, SID: sid, ExecutablePath: executable, State: tracking.ObservationForeground,
	}); err != nil {
		t.Fatal(err)
	}
	decision, err = replacement.ReadDecision(exchangeCtx)
	if err != nil || decision.Access != managedapps.AccessAllowed {
		t.Fatalf("foreground reply during close = %+v, error = %v, want allowed", decision, err)
	}
	assertGrants("game", "writer")
	if err := replacement.Close(); err != nil {
		t.Fatal(err)
	}
	assertGrants("writer")
	secondTimer := waitForCloseTimer()
	secondLost := waitForRestart()
	if secondLost.ID <= firstLost.ID || restartCalls.Load() != 2 {
		t.Errorf("restart calls = %d, first lost = %+v, second lost = %+v, want one restart per loss",
			restartCalls.Load(), firstLost, secondLost)
	}

	recovered, err := observationpipe.Dial(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	defer recovered.Close()
	if err := recovered.Send(ctx, tracking.Observation{
		SessionID: sessionID, SID: sid, ExecutablePath: executable, State: tracking.ObservationForeground,
	}); err != nil {
		t.Fatal(err)
	}
	decision, err = recovered.ReadDecision(ctx)
	if err != nil || decision.Access != managedapps.AccessAllowed {
		t.Fatalf("foreground reply after recovery = %+v, error = %v, want allowed", decision, err)
	}
	select {
	case <-secondTimer.stopped:
	case <-ctx.Done():
		t.Fatal("confirmed replacement did not stop the helper-loss timer")
	}
}

func TestServeUpdatesLaunchPolicyWithoutForegroundObservations(t *testing.T) {
	start := time.Date(2026, time.December, 8, 15, 0, 0, 0, time.UTC)
	name := fmt.Sprintf(`\\.\pipe\go-screen-time-launch-test-%d-%d`, os.Getpid(), time.Now().UnixNano())
	listener, err := observationpipe.Listen(name)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	ticks := make(chan time.Time)
	built := make(chan time.Time, 4)
	applied := make(chan string, 4)
	reports := make(chan Report, 4)
	var clock atomic.Int64
	clock.Store(start.UnixNano())
	importFailure := errors.New("test policy import failed")
	attempts := 0
	updater := newLaunchPolicyUpdater(
		func(at time.Time) ([]byte, error) {
			built <- at
			if at.Before(start.Add(2 * time.Second)) {
				return []byte("allowed"), nil
			}
			return []byte("blocked"), nil
		},
		func(_ context.Context, data []byte) error {
			attempts++
			applied <- string(data)
			if attempts == 2 {
				return importFailure
			}
			return nil
		},
	)
	done := make(chan error, 1)
	go func() {
		done <- serveWithLaunchPolicy(ctx, listener, control.NewObservationIntake(nil),
			func() (string, error) { return "", nil },
			func() time.Time { return time.Unix(0, clock.Load()).UTC() },
			func(report Report) { reports <- report }, nil, updater, ticks)
	}()

	assertBuild := func(at time.Time) {
		t.Helper()
		select {
		case got := <-built:
			if !got.Equal(at) {
				t.Errorf("built for %v, want %v", got, at)
			}
		case <-ctx.Done():
			t.Fatalf("wait for policy build: %v", ctx.Err())
		}
	}
	assertApply := func(want string) {
		t.Helper()
		select {
		case got := <-applied:
			if got != want {
				t.Errorf("applied %q, want %q", got, want)
			}
		case <-ctx.Done():
			t.Fatalf("wait for policy import: %v", ctx.Err())
		}
	}
	tick := func(after time.Duration) {
		t.Helper()
		at := start.Add(after)
		clock.Store(at.UnixNano())
		select {
		case ticks <- at.Add(-time.Hour): // Use the service clock, even for an old tick.
		case <-ctx.Done():
			t.Fatalf("send policy tick: %v", ctx.Err())
		}
		assertBuild(at)
	}

	assertBuild(start)
	assertApply("allowed")
	tick(time.Second)
	tick(2 * time.Second)
	assertApply("blocked")
	select {
	case report := <-reports:
		if !errors.Is(report.Err, importFailure) {
			t.Errorf("policy update report = %+v, want import failure", report)
		}
	case <-ctx.Done():
		t.Fatalf("wait for import failure report: %v", ctx.Err())
	}
	tick(3 * time.Second)
	assertApply("blocked")
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("service stopped with %v, want context cancellation", err)
		}
	case <-time.After(5 * time.Second):
		stack := make([]byte, 64<<10)
		n := runtime.Stack(stack, true)
		t.Fatalf("service did not stop after cancellation\n%s", stack[:n])
	}
}

func TestServeBooksWithServiceTimeAndLeavesReconnectGap(t *testing.T) {
	sid, sessionID := testWindowsIdentity(t)
	const executable = `C:\Games\Example\game.exe`
	start := time.Date(2026, time.November, 27, 15, 0, 0, 0, time.UTC)

	registry := testServiceRegistry(t, sid, executable)
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "usage.db"), time.UTC)
	if err != nil {
		t.Fatalf("open SQLite ledger: %v", err)
	}
	defer store.Close()

	controller, err := control.NewController(registry, store, 15*time.Second)
	if err != nil {
		t.Fatalf("create controller: %v", err)
	}

	name := fmt.Sprintf(`\\.\pipe\go-screen-time-service-test-%d-%d`,
		os.Getpid(), time.Now().UnixNano())
	listener, err := observationpipe.Listen(name)
	if err != nil {
		t.Fatalf("listen on test pipe: %v", err)
	}
	defer listener.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	var clock atomic.Int64
	clock.Store(start.UnixNano())
	var activeSession atomic.Value
	activeSession.Store(sessionID)

	reports := make(chan Report, 16)
	done := make(chan error, 1)
	go func() {
		done <- Serve(
			ctx,
			listener,
			control.NewObservationIntake(controller),
			func() (string, error) { return activeSession.Load().(string), nil },
			func() time.Time { return time.Unix(0, clock.Load()).UTC() },
			func(report Report) { reports <- report },
		)
	}()

	dial := func() *observationpipe.Sender {
		t.Helper()
		sender, err := observationpipe.Dial(ctx, name)
		if err != nil {
			t.Fatalf("dial observation service: %v", err)
		}
		t.Cleanup(func() { _ = sender.Close() })
		return sender
	}

	nextReport := func() Report {
		t.Helper()
		select {
		case report := <-reports:
			if report.Err != nil {
				t.Fatalf("service report: %v", report.Err)
			}
			return report
		case <-ctx.Done():
			t.Fatalf("wait for service report: %v", ctx.Err())
			return Report{}
		}
	}

	send := func(sender *observationpipe.Sender, seconds int, want managedapps.AccessDecision) (Report, control.Decision) {
		t.Helper()
		at := start.Add(time.Duration(seconds) * time.Second)
		clock.Store(at.UnixNano())

		observation := tracking.Observation{
			At:             start.AddDate(0, 0, 2),
			SessionID:      sessionID,
			SID:            sid,
			ExecutablePath: executable,
			State:          tracking.ObservationForeground,
		}
		if err := sender.Send(ctx, observation); err != nil {
			t.Fatalf("send observation: %v", err)
		}
		reply, err := sender.ReadDecision(ctx)
		if err != nil {
			t.Fatalf("read service reply: %v", err)
		}
		if reply.Access != want {
			t.Errorf("pipe reply = %q, want %q", reply.Access, want)
		}
		if want == "" && reply != (control.Decision{}) {
			t.Errorf("ignored observation returned a nonempty decision: %+v", reply)
		}
		report := nextReport()
		if report.Disconnected || report.Decision != want || !report.Observation.At.Equal(at) {
			t.Errorf("report = %+v, want decision %q at %v", report, want, at)
		}
		return report, reply
	}

	assertUsage := func(want time.Duration) {
		t.Helper()
		got, err := store.BudgetTotals(sid, "game", start)
		if err != nil {
			t.Fatalf("read usage: %v", err)
		}
		if got.SharedRegular != want || got.AppRegular != want {
			t.Errorf("usage = %+v, want %s shared and app regular", got, want)
		}
	}

	first := dial()
	firstReport, firstReply := send(first, 0, managedapps.AccessAllowed)
	wantWarning := control.Warning{
		Reason:    control.StopBudget,
		Remaining: 12 * time.Second,
		Threshold: 30 * time.Second,
	}
	if firstReply.Warning == nil || *firstReply.Warning != wantWarning {
		t.Errorf("first warning = %+v, want %+v", firstReply.Warning, wantWarning)
	}

	_, repeatedReply := send(first, 5, managedapps.AccessAllowed)
	if repeatedReply.Warning != nil {
		t.Errorf("second observation repeated the warning: %+v", repeatedReply.Warning)
	}
	assertUsage(5 * time.Second)

	clock.Store(start.Add(8 * time.Second).UnixNano())
	if err := first.Close(); err != nil {
		t.Fatalf("close first connection: %v", err)
	}
	disconnected := nextReport()
	if !disconnected.Disconnected || disconnected.ConnectionID != firstReport.ConnectionID {
		t.Errorf("disconnect report = %+v, want first connection", disconnected)
	}

	second := dial()
	secondReport, _ := send(second, 10, managedapps.AccessAllowed)
	if secondReport.ConnectionID == 0 || secondReport.ConnectionID == firstReport.ConnectionID {
		t.Errorf("reconnect reused connection ID %d", secondReport.ConnectionID)
	}
	send(second, 15, managedapps.AccessAllowed)
	assertUsage(10 * time.Second)

	// The service observes Windows selecting a different session without a helper.
	activeSession.Store(sessionID + "0")
	send(second, 17, "")
	send(second, 20, "")
	assertUsage(12 * time.Second)

	activeSession.Store(sessionID)
	_, blocked := send(second, 21, managedapps.AccessBlocked)
	if blocked.Warning != nil {
		t.Errorf("blocked response contains an advance warning: %+v", blocked.Warning)
	}

	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("Serve returned %v, want context.Canceled", err)
		}
	case <-time.After(3 * time.Second):
		t.Error("service did not stop after cancellation")
	}
}

func testWindowsIdentity(t *testing.T) (sid, sessionID string) {
	t.Helper()

	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatalf("read test process SID: %v", err)
	}
	var id uint32
	if err := windows.ProcessIdToSessionId(uint32(os.Getpid()), &id); err != nil {
		t.Fatalf("read test process session ID: %v", err)
	}
	return user.User.Sid.String(), strconv.FormatUint(uint64(id), 10)
}

func testServiceRegistry(t *testing.T, sid, executable string) *managedapps.Registry {
	t.Helper()

	endOfDay, err := policy.NewTimeOfDay(24, 0)
	if err != nil {
		t.Fatalf("create end of day: %v", err)
	}
	window, err := policy.NewUsageWindow(policy.TimeOfDay{}, endOfDay)
	if err != nil {
		t.Fatalf("create usage window: %v", err)
	}

	registry, err := managedapps.NewRegistry([]managedapps.ChildProfile{{
		SID: sid,
		Apps: []managedapps.App{{
			ID:              "game",
			ExecutablePaths: []string{executable},
			Policy: &policy.AppAccessPolicy{
				Schedule: policy.UsageSchedule{
					WeekdayWindows: []policy.UsageWindow{window},
				},
				SharedBudget: policy.DailyBudget{WeekdayLimit: time.Hour},
				AppLimit:     &policy.AppDailyLimit{Limit: 12 * time.Second},
			},
		}},
	}})
	if err != nil {
		t.Fatalf("create registry: %v", err)
	}
	return registry
}
