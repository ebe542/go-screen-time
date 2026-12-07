package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestRunRedeemBonusWithDialogShowsResult(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Writer bonus.gstbonus")
	if err := os.WriteFile(path, []byte{0xc1, 0x00, 0xff}, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name     string
		path     string
		accepted bool
		want     string
	}{
		{"accepted", path, true, "Bonus redeemed."},
		{"rejected", path, false, "bonus was not redeemed"},
		{"missing file", filepath.Join(filepath.Dir(path), "missing.gstbonus"), false, "read bonus file"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var calls []string
			client := &testBonusPipeClient{calls: &calls, accepted: tt.accepted}
			shown := 0
			err := runRedeemBonusWithDialog(context.Background(), []string{tt.path},
				func(context.Context, string) (bonusPipeClient, error) { return client, nil },
				func(message string, isError bool) error {
					shown++
					if !strings.Contains(message, tt.want) || isError == tt.accepted {
						t.Errorf("dialog = %q, error style = %t, want %q and error style %t", message, isError, tt.want, !tt.accepted)
					}
					return nil
				},
			)
			if shown != 1 || (err == nil) != tt.accepted {
				t.Errorf("dialog shown %d times, error = %v, want one dialog and success = %t", shown, err, tt.accepted)
			}
		})
	}
}

func TestRunRedeemBonusReadsFileAndVerifiesService(t *testing.T) {
	const pipe = `\\.\pipe\go-screen-time-test`
	message := []byte{0xc1, 0x00, 0xff, 0x0a, 0x80}
	path := filepath.Join(t.TempDir(), "Writer bonus.gstbonus")
	if err := os.WriteFile(path, message, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name      string
		path      string
		verifyErr error
		accepted  bool
		wantError string
		wantCalls []string
	}{
		{name: "accepted", path: path, accepted: true, wantCalls: []string{"dial", "verify", "send", "read", "close"}},
		{name: "missing file", path: filepath.Join(filepath.Dir(path), "missing.gstbonus"), wantError: "read bonus file"},
		{name: "unverified service", path: path, verifyErr: errors.New("unexpected service PID"), wantError: "unexpected service PID", wantCalls: []string{"dial", "verify", "close"}},
		{name: "rejected", path: path, wantError: "bonus was not redeemed", wantCalls: []string{"dial", "verify", "send", "read", "close"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var output bytes.Buffer
			var calls []string
			client := &testBonusPipeClient{
				calls: &calls, verifyErr: tt.verifyErr, accepted: tt.accepted,
			}
			err := runRedeemBonus(context.Background(), []string{"-pipe", pipe, tt.path}, &output,
				func(_ context.Context, name string) (bonusPipeClient, error) {
					calls = append(calls, "dial")
					if name != pipe {
						t.Errorf("pipe = %q, want %q", name, pipe)
					}
					return client, nil
				})
			if !slices.Equal(calls, tt.wantCalls) {
				t.Errorf("calls = %v, want %v", calls, tt.wantCalls)
			}
			if slices.Contains(tt.wantCalls, "send") && !bytes.Equal(client.message, message) {
				t.Errorf("sent bytes = %x, want %x", client.message, message)
			}
			if tt.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantError) {
					t.Errorf("error = %v, want %q", err, tt.wantError)
				}
				if output.Len() != 0 {
					t.Errorf("failed redemption wrote output: %q", output.String())
				}
				return
			}
			if err != nil || strings.TrimSpace(output.String()) != "Bonus redeemed." {
				t.Errorf("error = %v, output = %q, want successful redemption", err, output.String())
			}
		})
	}
}

type testBonusPipeClient struct {
	calls     *[]string
	verifyErr error
	accepted  bool
	message   []byte
}

func (c *testBonusPipeClient) VerifyGoScreenTimeService() error {
	*c.calls = append(*c.calls, "verify")
	return c.verifyErr
}

func (c *testBonusPipeClient) SendBonus(_ context.Context, message []byte) error {
	*c.calls = append(*c.calls, "send")
	c.message = message
	return nil
}

func (c *testBonusPipeClient) ReadBonusResult(context.Context) (bool, error) {
	*c.calls = append(*c.calls, "read")
	return c.accepted, nil
}

func (c *testBonusPipeClient) Close() error {
	*c.calls = append(*c.calls, "close")
	return nil
}
