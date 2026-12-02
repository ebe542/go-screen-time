package observationpipe

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/ebe542/go-screen-time/internal/control"
	"github.com/ebe542/go-screen-time/internal/usage"
)

func TestWindowsParentPipeUsesClientTokenAndRequiresLoginAfterReconnect(t *testing.T) {
	const password = "test parent password"
	day := time.Date(2026, time.November, 30, 0, 0, 0, 0, time.UTC)
	login := control.NewParentLogin(control.NewParentAuthenticator([]string{currentTestPeer(t).SID}, func(candidate string) bool {
		return candidate == password
	}))
	read := func(string, time.Time) (usage.DailyUsage, error) {
		return usage.DailyUsage{Actual: time.Minute}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	name := fmt.Sprintf(`\\.\pipe\go-screen-time-parent-test-%d-%d`, os.Getpid(), time.Now().UnixNano())
	listener, err := Listen(name)
	if err != nil {
		t.Fatalf("listen on parent pipe: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })

	for i := range 2 {
		done := make(chan error, 1)
		go func() {
			receiver, err := listener.Accept(ctx)
			if err != nil {
				done <- err
				return
			}
			defer receiver.Close()
			done <- receiver.ServeParent(ctx, login, read, func() time.Time { return day })
		}()
		sender, err := Dial(ctx, name)
		if err != nil {
			t.Fatalf("dial parent pipe: %v", err)
		}
		t.Cleanup(func() { _ = sender.Close() })
		client := newParentClient(sender.conn, func() error {
			pid, err := sender.ServerPID()
			if err != nil {
				return err
			}
			if pid != uint32(os.Getpid()) {
				return fmt.Errorf("unexpected parent pipe server PID %d", pid)
			}
			return nil
		})
		if _, err := client.DailyUsage(ctx, "child-a", day); !errors.Is(err, control.ErrParentLoginRequired) {
			t.Fatalf("connection %d before login: %v", i+1, err)
		}
		if err := client.Login(ctx, password); err != nil {
			t.Fatalf("connection %d login with allowlisted Windows SID: %v", i+1, err)
		}
		if got, err := client.DailyUsage(ctx, "child-a", day); err != nil || got.Actual != time.Minute {
			t.Fatalf("connection %d daily usage = %+v, %v, want 1m and no error", i+1, got, err)
		}
		_ = sender.Close()
		select {
		case <-done:
		case <-ctx.Done():
			t.Fatalf("connection %d did not finish: %v", i+1, ctx.Err())
		}
	}
}
