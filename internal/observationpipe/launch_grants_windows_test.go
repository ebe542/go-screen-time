package observationpipe

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/ebe542/go-screen-time/internal/managedapps"
)

func TestLaunchPolicyRequestsShareListener(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	name := fmt.Sprintf(`\\.\pipe\go-screen-time-launch-grants-test-%d-%d`, os.Getpid(), time.Now().UnixNano())
	listener, err := Listen(name)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	const child = "S-1-5-21-100-200-300-1001"
	buildErr := errors.New("unknown app")
	var received []map[string][]string
	served := make(chan error, 1)
	go func() {
		for range 3 {
			receiver, err := listener.Accept(ctx)
			if err != nil {
				served <- err
				return
			}
			err = receiver.serveLaunchPolicyRequest(ctx, func(ctx context.Context) ([]byte, error) {
				return readFrame(ctx, receiver.conn)
			}, func(grants map[string][]string) ([]byte, error) {
				received = append(received, grants)
				if len(grants[child]) != 0 {
					return nil, buildErr
				}
				return []byte("<AppLockerPolicy/>"), nil
			})
			_ = receiver.Close()
			if err != nil {
				served <- err
				return
			}
		}
		served <- nil
	}()

	verify := func() error { return nil }
	for _, step := range []struct {
		name    string
		send    func(*Sender) error
		wantErr bool
	}{
		{name: "probe", send: func(sender *Sender) error { return sender.probeLaunchPolicy(ctx, verify) }},
		{name: "rejected grants", send: func(sender *Sender) error {
			return sender.buildLaunchPolicyGrants(ctx, map[string][]string{child: {"unknown"}}, verify)
		}, wantErr: true},
		{name: "accepted grants", send: func(sender *Sender) error {
			return sender.buildLaunchPolicyGrants(ctx, map[string][]string{child: {}}, verify)
		}},
	} {
		sender, err := Dial(ctx, name)
		if err != nil {
			t.Fatalf("%s: dial: %v", step.name, err)
		}
		err = step.send(sender)
		_ = sender.Close()
		if (err != nil) != step.wantErr {
			t.Fatalf("%s: error = %v, want error = %t", step.name, err, step.wantErr)
		}
	}
	select {
	case err := <-served:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if len(received) != 2 || len(received[0][child]) != 1 || received[0][child][0] != "unknown" {
		t.Fatalf("builder received %v, want only the two grant requests", received)
	}
	if appIDs, ok := received[1][child]; !ok || len(appIDs) != 0 {
		t.Fatalf("builder received %v, want an explicit empty grant list", received[1])
	}
}

func TestLaunchPolicyGrantsSendNothingToUnverifiedServer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sender, receiver := connectTestPipe(t, ctx)
	verifyErr := errors.New("test server identity mismatch")
	grants := map[string][]string{"S-1-5-21-100-200-300-1001": {"writer"}}
	if err := sender.buildLaunchPolicyGrants(ctx, grants, func() error { return verifyErr }); !errors.Is(err, verifyErr) {
		t.Errorf("send error = %v, want server identity mismatch", err)
	}
	readCtx, stop := context.WithTimeout(ctx, 200*time.Millisecond)
	defer stop()
	if payload, err := readFrame(readCtx, receiver.conn); err == nil || payload != nil {
		t.Errorf("unverified server received grants %q, read error = %v", payload, err)
	}
}

func TestServeLaunchPolicyGrants(t *testing.T) {
	const child = "S-1-5-21-100-200-300-1001"
	registry, err := managedapps.NewRegistry([]managedapps.ChildProfile{
		{SID: child, Apps: []managedapps.App{
			{ID: "writer", ExecutablePaths: []string{`C:\School\writer.exe`}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	authErr := errors.New("test client SID mismatch")

	for _, tt := range []struct {
		name    string
		appID   string
		readErr error
		wantOK  bool
	}{
		{name: "valid grants", appID: "writer", wantOK: true},
		{name: "invalid grants", appID: "unknown"},
		{name: "rejected identity", appID: "writer", readErr: authErr},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			sender, receiver := connectTestPipe(t, ctx)

			type result struct {
				err        error
				buildCalls int
			}
			served := make(chan result, 1)
			go func() {
				var outcome result
				outcome.err = receiver.serveLaunchPolicyRequest(ctx, func(ctx context.Context) ([]byte, error) {
					payload, err := readFrame(ctx, receiver.conn)
					if err != nil {
						return nil, err
					}
					return payload, tt.readErr
				}, func(grants map[string][]string) ([]byte, error) {
					outcome.buildCalls++
					return managedapps.BuildGrantedLaunchPolicyXML(registry, []string{`%WINDIR%\explorer.exe`}, grants)
				})
				_ = receiver.Close()
				served <- outcome
			}()

			if err := writeFrame(ctx, sender.conn, struct {
				Operation string              `json:"operation"`
				Grants    map[string][]string `json:"grants"`
			}{
				Operation: "build_grants",
				Grants:    map[string][]string{child: {tt.appID}},
			}); err != nil {
				t.Fatalf("send grants: %v", err)
			}
			payload, readErr := readFrame(ctx, sender.conn)
			outcome := <-served
			if tt.readErr != nil {
				if !errors.Is(outcome.err, tt.readErr) || outcome.buildCalls != 0 || readErr == nil || payload != nil {
					t.Fatalf("rejected client: outcome = %+v, payload = %q, read error = %v", outcome, payload, readErr)
				}
				return
			}
			if outcome.err != nil || outcome.buildCalls != 1 || readErr != nil {
				t.Fatalf("authenticated client: outcome = %+v, read error = %v", outcome, readErr)
			}
			var reply struct {
				OK *bool `json:"ok"`
			}
			if err := json.Unmarshal(payload, &reply); err != nil || reply.OK == nil || *reply.OK != tt.wantOK {
				t.Fatalf("reply = %q, decode error = %v, want ok = %t", payload, err, tt.wantOK)
			}
		})
	}
}
