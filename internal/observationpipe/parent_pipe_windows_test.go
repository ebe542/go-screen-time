package observationpipe

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/ebe542/go-screen-time/internal/control"
	"github.com/ebe542/go-screen-time/internal/usage"
)

func TestParentPipeSecurityAllowsOnlyConfiguredAccountsAndServicePrincipals(t *testing.T) {
	const first = "S-1-5-21-100-200-300-1001"
	const second = "S-1-5-21-100-200-300-1002"
	got, err := parentPipeSecurity([]string{first, second})
	if err != nil {
		t.Fatalf("build parent pipe ACL: %v", err)
	}
	const want = "D:P(A;;GA;;;SY)(A;;GA;;;OW)" +
		"(A;;GR;;;" + first + ")(A;;0x2;;;" + first + ")" +
		"(A;;GR;;;" + second + ")(A;;0x2;;;" + second + ")"
	if got != want {
		t.Errorf("parent pipe ACL = %q, want %q", got, want)
	}
	if _, err := windows.SecurityDescriptorFromString(got); err != nil {
		t.Errorf("Windows rejected parent pipe ACL: %v", err)
	}
}

func TestParentPipeSecurityRejectsInvalidAccountList(t *testing.T) {
	for _, tt := range []struct {
		name string
		sids []string
	}{
		{name: "empty list"},
		{name: "blank SID", sids: []string{""}},
		{name: "SDDL alias", sids: []string{"IU"}},
		{name: "embedded access rule", sids: []string{"S-1-5-21-100-200-300-1001)(A;;GA;;;WD"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if descriptor, err := parentPipeSecurity(tt.sids); err == nil || descriptor != "" {
				t.Errorf("parent pipe ACL = %q, error = %v, want no ACL and an error", descriptor, err)
			}
		})
	}
}

func TestDialParentVerifiesServiceAndClosesRejectedConnection(t *testing.T) {
	pid := uint32(os.Getpid())
	queryErr := errors.New("service status unavailable")
	for _, tt := range []struct {
		name    string
		pid     uint32
		running bool
		err     error
		wantOK  bool
	}{
		{name: "matching running service", pid: pid, running: true, wantOK: true},
		{name: "different PID", pid: pid + 1, running: true},
		{name: "stopped service", pid: pid},
		{name: "status query failed", err: queryErr},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			name := fmt.Sprintf(`\\.\pipe\go-screen-time-parent-dial-test-%d-%d`, os.Getpid(), time.Now().UnixNano())
			listener, err := ListenParent(name, []string{currentTestPeer(t).SID})
			if err != nil {
				t.Fatalf("listen on parent pipe: %v", err)
			}
			defer listener.Close()

			done := make(chan error, 1)
			go func() {
				receiver, err := listener.Accept(ctx)
				if err == nil {
					defer receiver.Close()
					_, _, err = receiver.Read(ctx)
				}
				done <- err
			}()

			client, err := dialParent(ctx, name, func() (uint32, bool, error) {
				return tt.pid, tt.running, tt.err
			})
			if client != nil {
				_ = client.Close()
			}
			if (client != nil) != tt.wantOK || (err == nil) != tt.wantOK ||
				(tt.err != nil && !errors.Is(err, tt.err)) {
				t.Errorf("dial returned client = %t and error = %v, want success = %t", client != nil, err, tt.wantOK)
			}
			select {
			case err := <-done:
				if err == nil || ctx.Err() != nil {
					t.Errorf("server read returned %v, want a closed connection", err)
				}
			case <-ctx.Done():
				t.Fatal("server did not see the client disconnect")
			}
		})
	}
}

func TestWindowsParentPipeUsesClientTokenAndRequiresLoginAfterReconnect(t *testing.T) {
	const password = "test parent password"
	day := time.Date(2026, time.November, 30, 0, 0, 0, 0, time.UTC)
	parentSIDs := []string{currentTestPeer(t).SID}
	login := control.NewParentLogin(control.NewParentAuthenticator(parentSIDs, func(candidate string) bool {
		return candidate == password
	}))
	read := func(string, time.Time) (usage.DailyUsage, error) {
		return usage.DailyUsage{Actual: time.Minute}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	name := fmt.Sprintf(`\\.\pipe\go-screen-time-parent-test-%d-%d`, os.Getpid(), time.Now().UnixNano())
	listener, err := ListenParent(name, parentSIDs)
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
