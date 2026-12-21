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

	"github.com/ebe542/go-screen-time/internal/control"
	"github.com/ebe542/go-screen-time/internal/managedapps"
)

func TestLaunchPolicyDeleteAppRuleRequiresAuthentication(t *testing.T) {
	request := control.ChildAppRuleDelete{
		ChildID: "S-1-5-21-100-200-300-1001", AppID: "game", ExpectedRevision: "before",
	}
	deleted := control.ChildRules{
		ChildID: request.ChildID, Revision: "after",
		Apps: []control.ChildAppRule{{ID: "writer", ExecutablePaths: []string{`C:\School\writer.exe`}}},
	}
	authErr := errors.New("test client identity rejected")
	for _, tt := range []struct {
		name      string
		authErr   error
		deleteErr error
	}{
		{name: "accepted"},
		{name: "revision conflict", deleteErr: control.ErrChildRulesConflict},
		{name: "unauthenticated", authErr: authErr},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			sender, receiver := connectTestPipe(t, ctx)
			done := make(chan error, 1)
			calls := 0
			go func() {
				err := receiver.serveLaunchPolicyOperationWithRules(ctx,
					func(ctx context.Context) ([]byte, error) {
						payload, err := readFrame(ctx, receiver.conn)
						return payload, errors.Join(err, tt.authErr)
					},
					nil, true, nil, nil, nil, nil, nil, nil,
					func(_ context.Context, got control.ChildAppRuleDelete) (control.ChildRules, error) {
						calls++
						if got != request {
							t.Errorf("delete request = %+v, want %+v", got, request)
						}
						return deleted, tt.deleteErr
					})
				_ = receiver.Close()
				done <- err
			}()
			got, err := sender.sendLaunchPolicyDeleteAppRule(ctx, request, func() error { return nil })
			select {
			case serverErr := <-done:
				if tt.authErr != nil {
					if !errors.Is(serverErr, tt.authErr) || calls != 0 || err == nil ||
						!reflect.DeepEqual(got, control.ChildRules{}) {
						t.Fatalf("server error = %v, calls = %d, client rules = %+v, client error = %v, want rejection before delete",
							serverErr, calls, got, err)
					}
					return
				}
				want := deleted
				if tt.deleteErr != nil {
					want = control.ChildRules{}
				}
				if serverErr != nil || calls != 1 || !errors.Is(err, tt.deleteErr) || !reflect.DeepEqual(got, want) {
					t.Fatalf("server error = %v, calls = %d, rules = %+v, error = %v, want rules %+v and error %v",
						serverErr, calls, got, err, want, tt.deleteErr)
				}
			case <-ctx.Done():
				t.Fatal("broker did not finish handling the delete request")
			}
		})
	}
}

func TestLaunchPolicyCreateAppRuleAuthenticatesBothPeers(t *testing.T) {
	testLaunchPolicyAppRuleWriteAuthenticatesBothPeers(t, false)
}

func TestLaunchPolicyEditAppRuleAuthenticatesBothPeers(t *testing.T) {
	testLaunchPolicyAppRuleWriteAuthenticatesBothPeers(t, true)
}

func testLaunchPolicyAppRuleWriteAuthenticatesBothPeers(t *testing.T, edit bool) {
	t.Helper()
	const child = "S-1-5-21-100-200-300-1001"
	const game = `C:\Games\game.exe`
	limit := int64(20)
	request := control.ChildAppRuleCreate{
		ChildID: child, ExpectedRevision: "before",
		App: control.AppRuleInput{
			ID: "game", ExecutablePaths: []string{game},
			Policy: &control.AppTimePolicyInput{
				AppLimitMinutes: &limit,
				WeekdayWindows:  []control.ChildUsageWindow{{Start: "14:00", End: "19:00"}},
			},
		},
	}
	created := control.ChildRules{
		ChildID: child, Revision: "after",
		Apps: []control.ChildAppRule{{ID: "game", ExecutablePaths: []string{game},
			Policy: &control.ChildAppPolicy{AppLimitMinutes: &limit, WeekdayWindows: request.App.Policy.WeekdayWindows}}},
	}
	verifyErr := errors.New("test broker identity mismatch")
	authErr := errors.New("test client identity rejected")
	for _, tt := range []struct {
		name      string
		verifyErr error
		authErr   error
		createErr error
	}{
		{name: "accepted"},
		{name: "revision conflict", createErr: control.ErrChildRulesConflict},
		{name: "unverified broker", verifyErr: verifyErr},
		{name: "unauthenticated client", authErr: authErr},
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
			send := func() (control.ChildRules, error) {
				if edit {
					return sender.sendLaunchPolicyEditAppRule(ctx, control.ChildAppRuleEdit(request), verify)
				}
				return sender.sendLaunchPolicyCreateAppRule(ctx, request, verify)
			}
			if tt.verifyErr != nil {
				got, err := send()
				if !verified || !errors.Is(err, tt.verifyErr) || !reflect.DeepEqual(got, control.ChildRules{}) {
					t.Fatalf("verified = %t, rules = %+v, error = %v, want the verification error", verified, got, err)
				}
				readCtx, stop := context.WithTimeout(ctx, 200*time.Millisecond)
				defer stop()
				if payload, err := readFrame(readCtx, receiver.conn); err == nil || payload != nil {
					t.Fatalf("unverified broker received %q, read error = %v", payload, err)
				}
				return
			}

			done := make(chan error, 1)
			calls := 0
			record := func(got control.ChildAppRuleCreate) (control.ChildRules, error) {
				calls++
				if !reflect.DeepEqual(got, request) {
					t.Errorf("app rule request = %+v, want %+v", got, request)
				}
				return created, tt.createErr
			}
			var createApp func(context.Context, control.ChildAppRuleCreate) (control.ChildRules, error)
			var editApp func(context.Context, control.ChildAppRuleEdit) (control.ChildRules, error)
			if edit {
				editApp = func(_ context.Context, got control.ChildAppRuleEdit) (control.ChildRules, error) {
					return record(control.ChildAppRuleCreate(got))
				}
			} else {
				createApp = func(_ context.Context, got control.ChildAppRuleCreate) (control.ChildRules, error) {
					return record(got)
				}
			}
			go func() {
				err := receiver.serveLaunchPolicyOperationWithRules(ctx,
					func(ctx context.Context) ([]byte, error) {
						payload, err := readFrame(ctx, receiver.conn)
						return payload, errors.Join(err, tt.authErr)
					},
					nil, true, nil, nil, nil, nil, createApp, editApp, nil)
				_ = receiver.Close()
				done <- err
			}()
			got, err := send()
			select {
			case serverErr := <-done:
				if !verified {
					t.Fatal("broker identity was not checked")
				}
				if tt.authErr != nil {
					if !errors.Is(serverErr, tt.authErr) || calls != 0 || err == nil ||
						!reflect.DeepEqual(got, control.ChildRules{}) {
						t.Fatalf("server error = %v, calls = %d, client rules = %+v, client error = %v, want rejection before write",
							serverErr, calls, got, err)
					}
					return
				}
				if serverErr != nil || calls != 1 {
					t.Fatalf("server error = %v, calls = %d, want one handled write request", serverErr, calls)
				}
				want := created
				if tt.createErr != nil {
					want = control.ChildRules{}
				}
				if !errors.Is(err, tt.createErr) || !reflect.DeepEqual(got, want) {
					t.Fatalf("rules = %+v, error = %v, want rules %+v and error %v", got, err, want, tt.createErr)
				}
			case <-ctx.Done():
				t.Fatal("broker did not finish handling the write request")
			}
		})
	}
}

func TestSendLaunchPolicyAppLimitUpdateVerifiesBrokerAndChecksReply(t *testing.T) {
	const child = "S-1-5-21-100-200-300-1001"
	request := control.AppLimitUpdate{
		ChildID: child, AppID: "game", LimitMinutes: 20, ExpectedRevision: "before",
	}
	updated := control.ChildRules{ChildID: child, Revision: "after", Apps: []control.ChildAppRule{}}
	verifyErr := errors.New("test broker identity mismatch")
	for _, tt := range []struct {
		name      string
		verifyErr error
		updateErr error
	}{
		{name: "accepted"},
		{name: "revision conflict", updateErr: control.ErrChildRulesConflict},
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
				got, err := sender.sendLaunchPolicyAppLimitUpdate(ctx, request, verify)
				if !verified || !errors.Is(err, tt.verifyErr) || !reflect.DeepEqual(got, control.ChildRules{}) {
					t.Fatalf("verified = %t, rules = %+v, error = %v, want the verification error", verified, got, err)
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
				err := receiver.serveLaunchPolicyOperationWithRules(ctx,
					func(ctx context.Context) ([]byte, error) { return readFrame(ctx, receiver.conn) },
					nil, true, nil, nil, nil,
					func(_ context.Context, got control.AppLimitUpdate) (control.ChildRules, error) {
						if got != request {
							t.Errorf("update = %+v, want %+v", got, request)
						}
						return updated, tt.updateErr
					}, nil, nil, nil)
				_ = receiver.Close()
				served <- err
			}()

			got, err := sender.sendLaunchPolicyAppLimitUpdate(ctx, request, verify)
			select {
			case err := <-served:
				if err != nil {
					t.Fatalf("broker could not send the update reply: %v", err)
				}
			case <-ctx.Done():
				t.Fatal("broker did not finish handling the update request")
			}
			want := updated
			if tt.updateErr != nil {
				want = control.ChildRules{}
			}
			if !verified || !errors.Is(err, tt.updateErr) || !reflect.DeepEqual(got, want) {
				t.Fatalf("verified = %t, rules = %+v, error = %v, want rules %+v and error %v",
					verified, got, err, want, tt.updateErr)
			}
		})
	}
}

func TestLaunchPolicyAppLimitUpdateRequiresAuthentication(t *testing.T) {
	const child = "S-1-5-21-100-200-300-1001"
	request := control.AppLimitUpdate{
		ChildID: child, AppID: "game", LimitMinutes: 20, ExpectedRevision: "before",
	}
	payload := []byte(`{"operation":"update_app_limit","update":{"child_id":"` + child +
		`","app_id":"game","limit_minutes":20,"expected_revision":"before"}}`)
	limit := int64(20)
	updated := control.ChildRules{
		ChildID: child, Revision: "after",
		Apps: []control.ChildAppRule{{ID: "game", ExecutablePaths: []string{`C:\Games\game.exe`},
			Policy: &control.ChildAppPolicy{AppLimitMinutes: &limit}}},
	}
	authErr := errors.New("test client identity rejected")
	for _, tt := range []struct {
		name       string
		authErr    error
		updateErr  error
		wantStatus string
	}{
		{name: "accepted", wantStatus: "ok"},
		{name: "stale revision", updateErr: control.ErrChildRulesConflict, wantStatus: "rules_conflict"},
		{name: "unauthenticated", authErr: authErr},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			sender, receiver := connectTestPipe(t, ctx)
			done := make(chan error, 1)
			calls := 0
			go func() {
				err := receiver.serveLaunchPolicyOperationWithRules(ctx,
					func(context.Context) ([]byte, error) { return payload, tt.authErr },
					nil, true, nil, nil, nil,
					func(_ context.Context, got control.AppLimitUpdate) (control.ChildRules, error) {
						calls++
						if got != request {
							t.Errorf("update = %+v, want %+v", got, request)
						}
						return updated, tt.updateErr
					}, nil, nil, nil)
				_ = receiver.Close()
				done <- err
			}()
			replyBytes, readErr := readFrame(ctx, sender.conn)
			select {
			case err := <-done:
				if tt.authErr != nil {
					if !errors.Is(err, tt.authErr) || calls != 0 || readErr == nil || replyBytes != nil {
						t.Fatalf("server error = %v, calls = %d, reply = %q, read error = %v, want rejection before update", err, calls, replyBytes, readErr)
					}
					return
				}
				var reply struct {
					Status string              `json:"status"`
					Rules  *control.ChildRules `json:"rules"`
				}
				if readErr != nil || json.Unmarshal(replyBytes, &reply) != nil || reply.Status != tt.wantStatus || calls != 1 {
					t.Fatalf("server error = %v, calls = %d, reply = %q, read error = %v, want %q", err, calls, replyBytes, readErr, tt.wantStatus)
				}
				if tt.updateErr == nil {
					if err != nil || !reflect.DeepEqual(reply.Rules, &updated) {
						t.Fatalf("server error = %v, reply = %q, want updated rules and revision", err, replyBytes)
					}
				} else if reply.Rules != nil {
					t.Fatalf("conflict reply = %q, want no rules", replyBytes)
				}
			case <-ctx.Done():
				t.Fatal("broker did not finish handling the app limit request")
			}
		})
	}
}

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
			revisions := map[string]string{child: "test-revision"}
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
					func(_ context.Context, _ map[string][]string, got map[string]string) error {
						if !reflect.DeepEqual(got, revisions) {
							return fmt.Errorf("grant revisions = %v, want %v", got, revisions)
						}
						return nil
					},
					nil, nil, load, nil, nil, nil, nil, nil)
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
			if err := grantClient.sendLaunchPolicyGrants(ctx, map[string][]string{child: {}}, revisions, func() error { return nil }); err != nil {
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
					}, nil, nil, nil, nil)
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
