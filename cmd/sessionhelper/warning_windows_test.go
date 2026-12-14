package main

import (
	"context"
	"encoding/xml"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ebe542/go-screen-time/internal/control"
)

func TestShowNativeWarningToastRespectsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := showNativeWarningToast(ctx, "GoScreenTime.SessionHelper", []byte("<toast/>"))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("show native warning toast = %v, want context cancellation", err)
	}
}

func TestDeliverWarningToast(t *testing.T) {
	deliveryErr := errors.New("test WinRT delivery failed")
	for _, tt := range []struct {
		name string
		err  error
	}{
		{name: "delivered"},
		{name: "delivery failed", err: deliveryErr},
	} {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			err := deliverWarningToast(context.Background(), "Über & Co.exe", 22500*time.Millisecond,
				func(ctx context.Context, appID string, payload []byte) error {
					calls++
					if _, ok := ctx.Deadline(); !ok {
						t.Error("toast delivery has no deadline")
					}
					if appID != "GoScreenTime.SessionHelper" {
						t.Errorf("app ID = %q, want GoScreenTime.SessionHelper", appID)
					}
					if !strings.Contains(string(payload), "<text>Über &amp; Co.exe</text>") ||
						!strings.Contains(string(payload), "<text>Noch 23 Sekunden</text>") {
						t.Errorf("unexpected warning XML: %s", payload)
					}
					return tt.err
				})
			if calls != 1 || !errors.Is(err, tt.err) {
				t.Errorf("delivery calls = %d, error = %v, want 1 call and error matching %v", calls, err, tt.err)
			}
		})
	}
}

func TestBuildWarningToastXML(t *testing.T) {
	for _, tt := range []struct {
		remaining time.Duration
		wantText  string
	}{
		{remaining: 500 * time.Millisecond, wantText: "Noch 1 Sekunde"},
		{remaining: 22500 * time.Millisecond, wantText: "Noch 23 Sekunden"},
	} {
		t.Run(tt.remaining.String(), func(t *testing.T) {
			const appName = "Game & Co.exe"
			var toast struct {
				XMLName xml.Name `xml:"toast"`
				Binding struct {
					Template string   `xml:"template,attr"`
					Text     []string `xml:"text"`
				} `xml:"visual>binding"`
			}
			payload, err := buildWarningToastXML(appName, tt.remaining)
			if err != nil {
				t.Fatalf("build notification XML: %v", err)
			}
			if err := xml.Unmarshal(payload, &toast); err != nil {
				t.Fatalf("decode notification XML: %v", err)
			}
			if toast.Binding.Template != "ToastGeneric" || len(toast.Binding.Text) != 2 ||
				toast.Binding.Text[0] != appName || toast.Binding.Text[1] != tt.wantText {
				t.Errorf("notification binding = %+v, want ToastGeneric with %q and %q",
					toast.Binding, appName, tt.wantText)
			}
		})
	}
}

func TestNotifyAdvanceWarning(t *testing.T) {
	const path = `C:\Games\Example\game.exe`
	const remaining = 23 * time.Second
	warning := &control.Warning{Remaining: remaining, Threshold: 30 * time.Second}
	verifyErr := errors.New("service identity could not be verified")
	notifyErr := errors.New("notification delivery failed")
	tests := []struct {
		name      string
		warning   *control.Warning
		verifyErr error
		notifyErr error
		wantCalls string
		wantErr   error
	}{
		{name: "no warning"},
		{name: "unverified service", warning: warning, verifyErr: verifyErr, wantCalls: "verify", wantErr: verifyErr},
		{name: "verified warning", warning: warning, wantCalls: "verify notify"},
		{name: "notification failure", warning: warning, notifyErr: notifyErr, wantCalls: "verify notify", wantErr: notifyErr},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var calls string
			err := notifyAdvanceWarning(tt.warning, path, func() error {
				calls += "verify"
				return tt.verifyErr
			}, func(appName string, gotRemaining time.Duration) error {
				calls += " notify"
				if appName != "game.exe" || gotRemaining != remaining {
					t.Errorf("notification = (%q, %s), want (%q, %s)", appName, gotRemaining, "game.exe", remaining)
				}
				return tt.notifyErr
			})
			if calls != tt.wantCalls || !errors.Is(err, tt.wantErr) {
				t.Errorf("calls = %q, error = %v, want %q and %v", calls, err, tt.wantCalls, tt.wantErr)
			}
		})
	}
}
