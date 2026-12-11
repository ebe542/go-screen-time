package observationpipe

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestServeLaunchPolicyRequestsContinuesAfterRejectedClient(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	name := fmt.Sprintf(`\\.\pipe\go-screen-time-launch-requests-test-%d-%d`, os.Getpid(), time.Now().UnixNano())
	listener, err := Listen(name)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	sid, err := windows.StringToSid("S-1-5-80-1-2-3-4-5")
	if err != nil {
		t.Fatal(err)
	}
	rejected := make(chan error, 2)
	done := make(chan error, 1)
	go func() {
		done <- ServeLaunchPolicyRequests(ctx, listener, sid, func(map[string][]string) ([]byte, error) {
			t.Error("candidate builder called for a client without the service SID")
			return nil, errors.New("unexpected candidate build")
		}, func(err error) { rejected <- err })
	}()
	for _, operation := range []string{"build_grants", "probe"} {
		sender, err := Dial(ctx, name)
		if err != nil {
			t.Fatalf("connect client for %s: %v", operation, err)
		}
		err = writeFrame(ctx, sender.conn, launchPolicyGrantsRequest{
			Operation: operation,
			Grants:    map[string][]string{"S-1-5-21-100-200-300-1001": {"writer"}},
		})
		if err != nil {
			_ = sender.Close()
			t.Fatalf("send %s: %v", operation, err)
		}
		select {
		case err := <-rejected:
			if err == nil || !strings.Contains(err.Error(), "service SID") {
				t.Errorf("%s error = %v, want missing service SID", operation, err)
			}
		case <-ctx.Done():
			_ = sender.Close()
			t.Fatalf("wait for rejection of %s: %v", operation, ctx.Err())
		}
		_ = sender.Close()
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("serve requests returned %v, want context cancellation", err)
		}
	case <-time.After(2 * time.Second):
		t.Error("request server did not stop after cancellation")
	}
}

func TestServeLaunchPolicyProbeRequiresWindowsServiceSID(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sender, receiver := connectTestPipe(t, ctx)
	serviceSID, err := windows.StringToSid("S-1-5-80-1-2-3-4-5")
	if err != nil {
		t.Fatal(err)
	}
	if err := writeFrame(ctx, sender.conn, launchPolicyProbeRequest{Operation: "probe"}); err != nil {
		t.Fatalf("send probe: %v", err)
	}
	if err := receiver.ServeLaunchPolicyProbe(ctx, serviceSID); err == nil || !strings.Contains(err.Error(), "service SID") {
		t.Errorf("serve probe error = %v, want the missing service SID error", err)
	}
	assertNoLaunchProbeFrame(t, ctx, sender)
}

func TestProbeLaunchPolicyRejectsUnregisteredPipeServer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sender, receiver := connectTestPipe(t, ctx)
	if err := sender.ProbeLaunchPolicy(ctx); err == nil || !strings.Contains(err.Error(), "verify launch policy server") {
		t.Errorf("probe error = %v, want the server identity error", err)
	}
	readCtx, stop := context.WithTimeout(ctx, 200*time.Millisecond)
	defer stop()
	if payload, err := readFrame(readCtx, receiver.conn); err == nil || payload != nil {
		t.Errorf("unregistered server received probe payload %q, read error = %v", payload, err)
	}
}

func assertNoLaunchProbeFrame(t *testing.T, ctx context.Context, sender *Sender) {
	t.Helper()
	readCtx, stop := context.WithTimeout(ctx, 200*time.Millisecond)
	defer stop()
	if payload, err := readFrame(readCtx, sender.conn); err == nil || payload != nil {
		t.Errorf("unauthenticated client received reply %q, read error = %v", payload, err)
	}
}

func TestLaunchPolicyProbeRepliesOnAuthenticatedPipe(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sender, receiver := connectTestPipe(t, ctx)
	served := make(chan error, 1)
	go func() {
		served <- receiver.serveLaunchPolicyProbe(ctx, func(ctx context.Context) ([]byte, error) {
			return readFrame(ctx, receiver.conn)
		})
	}()
	verified := false
	if err := sender.probeLaunchPolicy(ctx, func() error {
		verified = true
		return nil
	}); err != nil {
		t.Fatalf("probe launch policy server: %v", err)
	}
	if !verified {
		t.Error("client did not verify the launch policy server")
	}
	select {
	case err := <-served:
		if err != nil {
			t.Errorf("serve launch policy probe: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("server did not finish handling the probe")
	}
}

func TestLaunchPolicyProbeSendsNothingToUnverifiedServer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sender, receiver := connectTestPipe(t, ctx)
	verifyErr := errors.New("test server identity mismatch")
	if err := sender.probeLaunchPolicy(ctx, func() error { return verifyErr }); !errors.Is(err, verifyErr) {
		t.Errorf("probe error = %v, want server identity mismatch", err)
	}
	readCtx, stop := context.WithTimeout(ctx, 200*time.Millisecond)
	defer stop()
	if payload, err := readFrame(readCtx, receiver.conn); err == nil || payload != nil {
		t.Errorf("unverified server received probe payload %q, read error = %v", payload, err)
	}
}

func TestReadLaunchPolicyFrameRejectsClientWithoutServiceSID(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// Let the test process connect so the receiver must check its Windows token.
	sender, receiver := connectTestPipe(t, ctx)
	serviceSID, err := windows.StringToSid("S-1-5-80-1-2-3-4-5")
	if err != nil {
		t.Fatal(err)
	}
	if err := writeFrame(ctx, sender.conn, map[string]string{
		"operation": "probe", "service_sid": serviceSID.String(),
	}); err != nil {
		t.Fatalf("send probe: %v", err)
	}
	payload, err := receiver.readLaunchPolicyFrame(ctx, serviceSID)
	if err == nil || !strings.Contains(err.Error(), "service SID") {
		t.Errorf("read error = %v, want the missing service SID error", err)
	}
	if payload != nil {
		t.Errorf("unauthenticated client returned a payload: %q", payload)
	}
}

func TestTokenHasEnabledServiceSID(t *testing.T) {
	service, err := windows.StringToSid("S-1-5-80-1-2-3-4-5")
	if err != nil {
		t.Fatal(err)
	}
	other, err := windows.StringToSid("S-1-5-80-1-2-3-4-6")
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name   string
		groups []windows.SIDAndAttributes
		want   bool
	}{
		{"enabled service SID", []windows.SIDAndAttributes{{Sid: service, Attributes: windows.SE_GROUP_ENABLED}}, true},
		{"disabled service SID", []windows.SIDAndAttributes{{Sid: service, Attributes: windows.SE_GROUP_ENABLED_BY_DEFAULT}}, false},
		{"deny-only service SID", []windows.SIDAndAttributes{{Sid: service, Attributes: windows.SE_GROUP_USE_FOR_DENY_ONLY}}, false},
		{"different service SID", []windows.SIDAndAttributes{{Sid: other, Attributes: windows.SE_GROUP_ENABLED}}, false},
		{"missing service SID", nil, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := tokenHasEnabledServiceSID(tt.groups, service); got != tt.want {
				t.Errorf("token has enabled service SID = %t, want %t", got, tt.want)
			}
		})
	}
}

func TestLaunchPolicyPipeSecurityAllowsOnlyEnrolledService(t *testing.T) {
	const serviceSID = "S-1-5-80-1-2-3-4-5"
	security, err := launchPolicyPipeSecurity(serviceSID)
	if err != nil {
		t.Fatal(err)
	}
	const want = "D:P(D;;GA;;;NU)(A;;GA;;;SY)" +
		"(A;;GR;;;" + serviceSID + ")(A;;0x2;;;" + serviceSID + ")"
	if security != want {
		t.Errorf("launch policy pipe ACL = %q, want %q", security, want)
	}
	if _, err := windows.SecurityDescriptorFromString(security); err != nil {
		t.Errorf("Windows rejected the launch policy pipe ACL: %v", err)
	}
}

func TestLaunchPolicyPipeSecurityRejectsBroadAndInvalidIdentities(t *testing.T) {
	for _, sid := range []string{
		"", "S-1-5-19", "S-1-5-80-0", "S-1-5-21-100-200-300-1001",
		"S-1-5-80-1-2-3-4-5)(A;;GA;;;WD",
	} {
		t.Run(sid, func(t *testing.T) {
			if security, err := launchPolicyPipeSecurity(sid); err == nil || security != "" {
				t.Errorf("ACL for %q = %q, error = %v, want an error and no ACL", sid, security, err)
			}
		})
	}
}
