package observationpipe

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/ebe542/go-screen-time/internal/control"
	"github.com/ebe542/go-screen-time/internal/usage"
)

func TestParentProtocolRequiresLoginOnEachConnection(t *testing.T) {
	const parentSID = "S-1-5-21-100-200-300-1001"
	const password = "test parent password"
	const childID = "child-a"
	day := time.Date(2026, time.November, 30, 0, 0, 0, 0, time.UTC)
	login := control.NewParentLogin(control.NewParentAuthenticator([]string{parentSID}, func(candidate string) bool {
		return candidate == password
	}))
	read := func(id string, at time.Time) (usage.DailyUsage, error) {
		if id != childID || !at.Equal(day) {
			return usage.DailyUsage{}, errors.New("unexpected daily usage query")
		}
		return usage.DailyUsage{Actual: 3 * time.Minute}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	connect := func() (*parentClient, net.Conn) {
		clientConn, serverConn := net.Pipe()
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = serveParentConnection(ctx, serverConn,
				control.NewParentSession(parentSID, login, read), func() time.Time { return day })
		}()
		t.Cleanup(func() {
			_ = clientConn.Close()
			_ = serverConn.Close()
			select {
			case <-done:
			case <-ctx.Done():
				t.Error("parent connection handler did not finish")
			}
		})
		return newParentClient(clientConn, func() error { return nil }), clientConn
	}
	assertDenied := func(client *parentClient) {
		t.Helper()
		if got, err := client.DailyUsage(ctx, childID, day); !errors.Is(err, control.ErrParentLoginRequired) || got.Actual != 0 || len(got.Apps) != 0 {
			t.Fatalf("unauthenticated query = %+v, %v, want no usage and login required", got, err)
		}
	}

	client, conn := connect()
	assertDenied(client)
	if err := client.Login(ctx, "wrong"); err == nil {
		t.Fatal("wrong password was accepted")
	}
	assertDenied(client)
	if err := client.Login(ctx, password); err != nil {
		t.Fatalf("parent login: %v", err)
	}
	if got, err := client.DailyUsage(ctx, childID, day); err != nil || got.Actual != 3*time.Minute {
		t.Fatalf("daily usage = %+v, %v, want 3m and no error", got, err)
	}
	if err := conn.Close(); err != nil {
		t.Fatalf("close parent connection: %v", err)
	}
	reconnected, _ := connect()
	assertDenied(reconnected)
}

func TestParentClientDoesNotSendPasswordToUnverifiedServer(t *testing.T) {
	conn := &parentWriteSpy{}
	verifyErr := errors.New("unverified parent pipe server")
	client := newParentClient(conn, func() error { return verifyErr })
	if err := client.Login(context.Background(), "secret password"); !errors.Is(err, verifyErr) {
		t.Errorf("login error = %v, want %v", err, verifyErr)
	}
	if conn.writes != 0 {
		t.Errorf("client wrote %d times before verifying the server", conn.writes)
	}
}

type parentWriteSpy struct {
	net.Conn
	writes int
}

func (c *parentWriteSpy) SetWriteDeadline(time.Time) error { return nil }

func (c *parentWriteSpy) Write([]byte) (int, error) {
	c.writes++
	return 0, errors.New("unexpected write to unverified server")
}
