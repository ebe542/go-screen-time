package observationpipe

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"
)

func TestLaunchPolicyRestartCanCompleteWhileImportRuns(t *testing.T) {
	const child = "S-1-5-21-100-200-300-1001"
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	name := fmt.Sprintf(`\\.\pipe\go-screen-time-launch-concurrency-%d-%d`, os.Getpid(), time.Now().UnixNano())
	listener, err := Listen(name)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	importStarted := make(chan struct{})
	releaseImport := make(chan struct{})
	served := make(chan error, 1)
	go func() {
		served <- serveLaunchPolicyImportsWithReader(ctx, listener,
			func(ctx context.Context, receiver *Receiver) ([]byte, error) {
				return readFrame(ctx, receiver.conn)
			},
			func(ctx context.Context, _ map[string][]string) error {
				close(importStarted)
				select {
				case <-releaseImport:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			}, nil,
			func(_ context.Context, request HelperRestartRequest) error {
				if request.ChildSID != child || request.SessionID != "12" {
					t.Errorf("restart request = %+v, want the enrolled child session", request)
				}
				return nil
			}, nil)
	}()

	importClient, err := Dial(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	defer importClient.Close()
	importReply := make(chan error, 1)
	verify := func() error { return nil }
	go func() {
		importReply <- importClient.buildLaunchPolicyGrants(ctx, map[string][]string{child: {}}, verify)
	}()
	select {
	case <-importStarted:
	case <-ctx.Done():
		t.Fatal("first connection did not start importing")
	}

	restartCtx, stopRestart := context.WithTimeout(ctx, 2*time.Second)
	defer stopRestart()
	restartClient, err := Dial(restartCtx, name)
	if err != nil {
		t.Fatalf("dial for restart while import is running: %v", err)
	}
	defer restartClient.Close()
	request := HelperRestartRequest{ChildSID: child, SessionID: "12"}
	if err := restartClient.sendHelperRestart(restartCtx, request, verify); err != nil {
		t.Fatalf("restart while import is running: %v", err)
	}
	close(releaseImport)
	select {
	case err := <-importReply:
		if err != nil {
			t.Errorf("import after release: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("import did not finish")
	}
	cancel()
	select {
	case err := <-served:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("broker returned %v, want context cancellation", err)
		}
	case <-time.After(2 * time.Second):
		t.Error("broker did not stop after cancellation")
	}
}

func TestSendHelperLossCloseVerifiesBrokerAndChecksReply(t *testing.T) {
	request := HelperLossCloseRequest{
		ChildSID: "S-1-5-21-100-200-300-1001", SessionID: "12", AppIDs: []string{"game"},
	}
	verifyErr := errors.New("test broker identity mismatch")
	rejected := errors.New("test broker could not start the helper")
	for _, tt := range []struct {
		name      string
		verifyErr error
		closeErr  error
	}{
		{name: "accepted"},
		{name: "explicitly rejected", closeErr: rejected},
		{name: "unverified broker", verifyErr: verifyErr},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			sender, receiver := connectTestPipe(t, ctx)

			if tt.verifyErr != nil {
				err := sender.sendHelperLossClose(ctx, request, func() error { return tt.verifyErr })
				if !errors.Is(err, tt.verifyErr) {
					t.Errorf("send error = %v, want the broker verification error", err)
				}
				readCtx, stop := context.WithTimeout(ctx, 200*time.Millisecond)
				defer stop()
				if payload, err := readFrame(readCtx, receiver.conn); err == nil || payload != nil {
					t.Errorf("unverified broker received a close frame: %q, error = %v", payload, err)
				}
				return
			}

			served := make(chan error, 1)
			go func() {
				err := receiver.serveLaunchPolicyOperation(ctx,
					func(ctx context.Context) ([]byte, error) { return readFrame(ctx, receiver.conn) },
					nil, true,
					func(_ context.Context, got HelperLossCloseRequest) error {
						if got.ChildSID != request.ChildSID || got.SessionID != request.SessionID ||
							!slices.Equal(got.AppIDs, request.AppIDs) {
							t.Errorf("broker received %+v, want %+v", got, request)
						}
						return tt.closeErr
					},
					nil,
				)
				_ = receiver.Close()
				served <- err
			}()
			verified := false
			err := sender.sendHelperLossClose(ctx, request, func() error {
				verified = true
				return nil
			})
			if !verified || (err != nil) != (tt.closeErr != nil) {
				t.Errorf("broker verified = %t, send error = %v, want verification and rejection = %t", verified, err, tt.closeErr != nil)
			}
			select {
			case err := <-served:
				if !errors.Is(err, tt.closeErr) {
					t.Errorf("broker error = %v, want %v", err, tt.closeErr)
				}
			case <-ctx.Done():
				t.Fatal("broker did not finish handling the close request")
			}
		})
	}
}

func TestLaunchPolicyCloseDispatchRequiresAuthentication(t *testing.T) {
	const child = "S-1-5-21-100-200-300-1001"
	authErr := errors.New("test client identity rejected")
	payload := []byte(`{"operation":"close_after_helper_loss","close":{"child_sid":"S-1-5-21-100-200-300-1001","session_id":"12","app_ids":["game"]}}`)
	for _, tt := range []struct {
		name    string
		readErr error
	}{
		{name: "authenticated", readErr: nil},
		{name: "rejected", readErr: authErr},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			sender, receiver := connectTestPipe(t, ctx)
			type outcome struct {
				err   error
				calls int
			}
			done := make(chan outcome, 1)
			go func() {
				var result outcome
				result.err = receiver.serveLaunchPolicyOperation(ctx,
					func(context.Context) ([]byte, error) { return payload, tt.readErr },
					nil, true,
					func(_ context.Context, request HelperLossCloseRequest) error {
						result.calls++
						if request.ChildSID != child || request.SessionID != "12" ||
							len(request.AppIDs) != 1 || request.AppIDs[0] != "game" {
							t.Errorf("close request = %+v, want the enrolled game for the child session", request)
						}
						return nil
					},
					nil,
				)
				_ = receiver.Close()
				done <- result
			}()

			replyBytes, err := readFrame(ctx, sender.conn)
			result := <-done
			if tt.readErr != nil {
				if !errors.Is(result.err, authErr) || result.calls != 0 || err == nil || replyBytes != nil {
					t.Fatalf("outcome = %+v, reply = %q, read error = %v, want rejection before dispatch", result, replyBytes, err)
				}
				return
			}
			var reply launchPolicyProbeReply
			if err != nil || result.err != nil || result.calls != 1 ||
				json.Unmarshal(replyBytes, &reply) != nil || !reply.OK {
				t.Errorf("outcome = %+v, reply = %q, read error = %v, want success after one close request", result, replyBytes, err)
			}
		})
	}
}

func TestSendHelperRestartVerifiesBrokerAndChecksReply(t *testing.T) {
	request := HelperRestartRequest{ChildSID: "S-1-5-21-100-200-300-1001", SessionID: "12"}
	verifyErr := errors.New("test broker identity mismatch")
	restartErr := errors.New("test broker could not restart the helper")
	for _, tt := range []struct {
		name       string
		verifyErr  error
		restartErr error
	}{
		{name: "accepted"},
		{name: "rejected", restartErr: restartErr},
		{name: "unverified broker", verifyErr: verifyErr},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			sender, receiver := connectTestPipe(t, ctx)
			if tt.verifyErr != nil {
				err := sender.sendHelperRestart(ctx, request, func() error { return tt.verifyErr })
				if !errors.Is(err, tt.verifyErr) {
					t.Errorf("send error = %v, want the broker verification error", err)
				}
				readCtx, stop := context.WithTimeout(ctx, 200*time.Millisecond)
				defer stop()
				if payload, err := readFrame(readCtx, receiver.conn); err == nil || payload != nil {
					t.Errorf("unverified broker received %q, read error = %v", payload, err)
				}
				return
			}

			served := make(chan error, 1)
			go func() {
				err := receiver.serveLaunchPolicyOperation(ctx,
					func(ctx context.Context) ([]byte, error) { return readFrame(ctx, receiver.conn) },
					nil, true, nil,
					func(_ context.Context, got HelperRestartRequest) error {
						if got != request {
							t.Errorf("broker received %+v, want %+v", got, request)
						}
						return tt.restartErr
					})
				_ = receiver.Close()
				served <- err
			}()
			verified := false
			err := sender.sendHelperRestart(ctx, request, func() error {
				verified = true
				return nil
			})
			if !verified || (err != nil) != (tt.restartErr != nil) {
				t.Errorf("broker verified = %t, send error = %v, want verification and rejection = %t", verified, err, tt.restartErr != nil)
			}
			select {
			case err := <-served:
				if !errors.Is(err, tt.restartErr) {
					t.Errorf("broker error = %v, want %v", err, tt.restartErr)
				}
			case <-ctx.Done():
				t.Fatal("broker did not finish handling the restart request")
			}
		})
	}
}

func TestLaunchPolicyRestartDispatchRequiresAuthentication(t *testing.T) {
	authErr := errors.New("test client identity rejected")
	payload := []byte(`{"operation":"restart_helper","restart":{"child_sid":"S-1-5-21-100-200-300-1001","session_id":"12"}}`)
	for _, tt := range []struct {
		name    string
		readErr error
	}{
		{name: "authenticated"},
		{name: "rejected", readErr: authErr},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			sender, receiver := connectTestPipe(t, ctx)
			done := make(chan error, 1)
			calls := 0
			go func() {
				err := receiver.serveLaunchPolicyOperation(ctx,
					func(context.Context) ([]byte, error) { return payload, tt.readErr },
					nil, true, nil,
					func(_ context.Context, request HelperRestartRequest) error {
						calls++
						if request.ChildSID != "S-1-5-21-100-200-300-1001" || request.SessionID != "12" {
							t.Errorf("restart request = %+v, want the enrolled child session", request)
						}
						return nil
					})
				_ = receiver.Close()
				done <- err
			}()
			replyBytes, readErr := readFrame(ctx, sender.conn)
			select {
			case err := <-done:
				if tt.readErr != nil {
					if !errors.Is(err, tt.readErr) || calls != 0 || readErr == nil || replyBytes != nil {
						t.Errorf("server error = %v, calls = %d, reply = %q, read error = %v, want rejection before restart", err, calls, replyBytes, readErr)
					}
					return
				}
				var reply launchPolicyProbeReply
				if err != nil || calls != 1 || readErr != nil ||
					json.Unmarshal(replyBytes, &reply) != nil || !reply.OK {
					t.Errorf("server error = %v, calls = %d, reply = %q, read error = %v, want one acknowledged restart", err, calls, replyBytes, readErr)
				}
			case <-ctx.Done():
				t.Fatal("broker did not finish handling the restart request")
			}
		})
	}
}

func TestLaunchPolicyImportReplyWaitsForApply(t *testing.T) {
	const child = "S-1-5-21-100-200-300-1001"
	importErr := errors.New("test effective policy verification failed")

	for _, tt := range []struct {
		name string
		err  error
	}{
		{name: "verified import"},
		{name: "failed import", err: importErr},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			sender, receiver := connectTestPipe(t, ctx)
			started := make(chan map[string][]string, 1)
			release := make(chan struct{})
			served := make(chan error, 1)
			go func() {
				err := receiver.serveLaunchPolicyImportRequest(ctx, func(ctx context.Context) ([]byte, error) {
					return readFrame(ctx, receiver.conn)
				}, func(ctx context.Context, grants map[string][]string) error {
					started <- grants
					select {
					case <-release:
						return tt.err
					case <-ctx.Done():
						return ctx.Err()
					}
				})
				_ = receiver.Close()
				served <- err
			}()

			received := make(chan error, 1)
			go func() {
				received <- sender.buildLaunchPolicyGrants(ctx, map[string][]string{child: {"writer"}}, func() error {
					return nil
				})
			}()

			select {
			case grants := <-started:
				if ids := grants[child]; len(grants) != 1 || len(ids) != 1 || ids[0] != "writer" {
					t.Errorf("import received %v, want the writer grant", grants)
				}
			case <-ctx.Done():
				t.Fatal("import did not start")
			}
			select {
			case err := <-received:
				t.Fatalf("client completed before the import finished: %v", err)
			case <-time.After(100 * time.Millisecond):
			}
			close(release)

			var wantClientErr error
			if tt.err != nil {
				wantClientErr = ErrLaunchPolicyGrantsRejected
			}
			select {
			case err := <-received:
				if !errors.Is(err, wantClientErr) {
					t.Errorf("client error = %v, want %v", err, wantClientErr)
				}
			case <-ctx.Done():
				t.Fatal("client did not receive an import reply")
			}
			select {
			case err := <-served:
				if !errors.Is(err, tt.err) {
					t.Errorf("server error = %v, want %v", err, tt.err)
				}
			case <-ctx.Done():
				t.Fatal("server did not finish handling the import")
			}
		})
	}
}
