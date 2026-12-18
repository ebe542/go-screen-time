package observationpipe

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/ebe542/go-screen-time/internal/managedapps"
)

func TestReadLaunchPolicyRulesVerifiesBrokerAndChecksReply(t *testing.T) {
	const child = "S-1-5-21-100-200-300-1001"
	verifyErr := errors.New("test broker identity mismatch")
	for _, tt := range []struct {
		name      string
		reply     json.RawMessage
		verifyErr error
		wantRules bool
	}{
		{name: "accepted", reply: json.RawMessage(`{"ok":true,"profiles":[{"SID":"` + child + `","Apps":[{
			"ID":"writer","ExecutablePaths":["C:\\School\\writer.exe"],
			"Policy":{"AppLimit":{"Limit":600000000000}}
		}]}]}`), wantRules: true},
		{name: "rejected", reply: json.RawMessage(`{"ok":false}`)},
		{name: "invalid payload", reply: json.RawMessage(`{"ok":true,"profiles":"invalid"}`)},
		{name: "empty snapshot", reply: json.RawMessage(`{"ok":true,"profiles":[]}`)},
		{name: "unverified broker", verifyErr: verifyErr},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			sender, receiver := connectTestPipe(t, ctx)
			verified := false
			verify := func() error {
				verified = true
				return tt.verifyErr
			}
			if tt.verifyErr != nil {
				profiles, err := sender.readLaunchPolicyRules(ctx, verify)
				if !verified || !errors.Is(err, tt.verifyErr) || len(profiles) != 0 {
					t.Fatalf("verified = %t, profiles = %v, error = %v, want the verification error", verified, profiles, err)
				}
				readCtx, stop := context.WithTimeout(ctx, 200*time.Millisecond)
				defer stop()
				if payload, err := readFrame(readCtx, receiver.conn); err == nil || payload != nil {
					t.Fatalf("unverified broker received %q, read error = %v", payload, err)
				}
				return
			}

			served := make(chan error, 1)
			go func() {
				defer receiver.Close()
				payload, err := readFrame(ctx, receiver.conn)
				if err != nil {
					served <- err
					return
				}
				var request launchPolicyProbeRequest
				if err := json.Unmarshal(payload, &request); err != nil || request.Operation != "read_rules" {
					served <- fmt.Errorf("rules request = %q, decode error = %v", payload, err)
					return
				}
				served <- writeFrame(ctx, receiver.conn, tt.reply)
			}()

			profiles, err := sender.readLaunchPolicyRules(ctx, verify)
			select {
			case err := <-served:
				if err != nil {
					t.Fatal(err)
				}
			case <-ctx.Done():
				t.Fatal("broker did not finish handling the rules request")
			}
			if !verified {
				t.Fatal("broker identity was not checked")
			}
			if !tt.wantRules {
				if err == nil || len(profiles) != 0 {
					t.Fatalf("profiles = %v, error = %v, want rejection without rules", profiles, err)
				}
				return
			}
			if err != nil || len(profiles) != 1 || profiles[0].SID != child || len(profiles[0].Apps) != 1 {
				t.Fatalf("profiles = %v, error = %v, want one child with one app", profiles, err)
			}
			app := profiles[0].Apps[0]
			if app.ID != "writer" || !reflect.DeepEqual(app.ExecutablePaths, []string{`C:\School\writer.exe`}) ||
				app.Policy == nil || app.Policy.AppLimit == nil || app.Policy.AppLimit.Limit != 10*time.Minute {
				t.Fatalf("app = %+v, want writer with its executable path and ten-minute limit", app)
			}
		})
	}
}

func TestLaunchPolicyRulesShareImportListener(t *testing.T) {
	const child = "S-1-5-21-100-200-300-1001"
	for _, withRules := range []bool{true, false} {
		t.Run(fmt.Sprintf("rules_enabled_%t", withRules), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			name := fmt.Sprintf(`\\.\pipe\go-screen-time-launch-rules-%d-%d`, os.Getpid(), time.Now().UnixNano())
			listener, err := Listen(name)
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()

			profiles := []managedapps.ChildProfile{{SID: child}}
			var load func(context.Context) ([]managedapps.ChildProfile, error)
			if withRules {
				load = func(context.Context) ([]managedapps.ChildProfile, error) { return profiles, nil }
			}
			served := make(chan error, 1)
			go func() {
				served <- serveLaunchPolicyImportsWithRulesReader(ctx, listener,
					func(ctx context.Context, receiver *Receiver) ([]byte, error) {
						return readFrame(ctx, receiver.conn)
					},
					func(context.Context, map[string][]string) error { return nil },
					nil, nil, load, nil)
			}()

			client, err := Dial(ctx, name)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			if err := writeFrame(ctx, client.conn, launchPolicyProbeRequest{Operation: "read_rules"}); err != nil {
				t.Fatal(err)
			}
			payload, err := readFrame(ctx, client.conn)
			if withRules {
				var reply struct {
					OK       bool                       `json:"ok"`
					Profiles []managedapps.ChildProfile `json:"profiles"`
				}
				if err != nil || json.Unmarshal(payload, &reply) != nil ||
					!reply.OK || !reflect.DeepEqual(reply.Profiles, profiles) {
					t.Fatalf("rules reply = %q, error = %v, want the stored profiles", payload, err)
				}
			} else if err == nil {
				var reply struct {
					OK       bool                       `json:"ok"`
					Profiles []managedapps.ChildProfile `json:"profiles"`
				}
				if json.Unmarshal(payload, &reply) != nil || reply.OK || len(reply.Profiles) != 0 {
					t.Fatalf("rules reply = %q, want rejection without profiles", payload)
				}
			} else if ctx.Err() != nil {
				t.Fatalf("waiting for rejection: %v", err)
			}

			grantClient, err := Dial(ctx, name)
			if err != nil {
				t.Fatal(err)
			}
			defer grantClient.Close()
			if err := grantClient.buildLaunchPolicyGrants(ctx, map[string][]string{child: {}}, func() error { return nil }); err != nil {
				t.Fatalf("grant request on the same listener: %v", err)
			}
			cancel()
			select {
			case err := <-served:
				if !errors.Is(err, context.Canceled) {
					t.Errorf("listener returned %v, want cancellation", err)
				}
			case <-time.After(2 * time.Second):
				t.Error("listener did not stop after cancellation")
			}
		})
	}
}

func TestLaunchPolicyRulesDispatchRequiresAuthentication(t *testing.T) {
	var profiles []managedapps.ChildProfile
	if err := json.Unmarshal([]byte(`[{
		"SID": "S-1-5-21-100-200-300-1001",
		"Apps": [{
			"ID": "writer",
			"ExecutablePaths": ["C:\\School\\writer.exe"],
			"Policy": {
				"AppLimit": {"Limit": 600000000000},
				"Schedule": {"WeekdayWindows": [{"start_minute": 840, "end_minute": 1140}]}
			}
		}]
	}]`), &profiles); err != nil {
		t.Fatal(err)
	}

	authErr := errors.New("test client identity rejected")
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
				err := receiver.serveLaunchPolicyOperationWithRules(ctx,
					func(context.Context) ([]byte, error) {
						return []byte(`{"operation":"read_rules"}`), tt.readErr
					},
					nil, true, nil, nil,
					func(context.Context) ([]managedapps.ChildProfile, error) {
						calls++
						return profiles, nil
					})
				_ = receiver.Close()
				done <- err
			}()

			payload, readErr := readFrame(ctx, sender.conn)
			select {
			case err := <-done:
				if tt.readErr != nil {
					if !errors.Is(err, authErr) || calls != 0 || readErr == nil || payload != nil {
						t.Fatalf("server error = %v, calls = %d, reply = %q, read error = %v, want rejection before loading rules", err, calls, payload, readErr)
					}
					return
				}
				var reply struct {
					OK       bool                       `json:"ok"`
					Profiles []managedapps.ChildProfile `json:"profiles"`
				}
				decodeErr := json.Unmarshal(payload, &reply)
				if err != nil || calls != 1 || readErr != nil || decodeErr != nil ||
					!reply.OK || !reflect.DeepEqual(reply.Profiles, profiles) {
					t.Fatalf("server error = %v, calls = %d, reply = %q, read error = %v, decode error = %v, want the complete profiles", err, calls, payload, readErr, decodeErr)
				}
			case <-ctx.Done():
				t.Fatal("broker did not finish handling the rules request")
			}
		})
	}
}
