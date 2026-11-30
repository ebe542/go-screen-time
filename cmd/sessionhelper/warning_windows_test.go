package main

import (
	"context"
	"encoding/xml"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/ebe542/go-screen-time/internal/control"
)

func TestNewWarningToastCommand(t *testing.T) {
	const powershell = `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`
	const payload = `<toast><text>Über &amp; Co.exe</text></toast>`
	ctx := context.Background()
	cmd := newWarningToastCommand(ctx, powershell, []byte(payload))
	other := newWarningToastCommand(ctx, powershell, []byte(`<toast/>`))
	if cmd.Path != powershell || !slices.Equal(cmd.Args, other.Args) {
		t.Fatalf("PowerShell command varies with payload or uses unexpected executable: %q, %q", cmd.Path, cmd.Args)
	}
	if !slices.Contains(cmd.Args, "-NoProfile") || !slices.Contains(cmd.Args, "-NonInteractive") ||
		!strings.Contains(strings.Join(cmd.Args, " "), "GoScreenTime.SessionHelper") {
		t.Errorf("PowerShell command is missing notification options: %q", cmd.Args)
	}
	if cmd.SysProcAttr == nil || cmd.SysProcAttr.CreationFlags&windows.CREATE_NO_WINDOW == 0 {
		t.Error("PowerShell command can open a console window")
	}
	if cmd.Stdin == nil {
		t.Fatal("PowerShell command has no standard input")
	}
	got, err := io.ReadAll(cmd.Stdin)
	if err != nil || string(got) != payload {
		t.Errorf("standard input = %q, error = %v, want %q", got, err, payload)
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
