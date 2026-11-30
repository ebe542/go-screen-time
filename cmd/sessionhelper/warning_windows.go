package main

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/sys/windows"

	"github.com/ebe542/go-screen-time/internal/control"
)

func notifyAdvanceWarning(
	warning *control.Warning,
	executablePath string,
	verifyService func() error,
	notify func(appName string, remaining time.Duration) error,
) error {
	if warning == nil {
		return nil
	}
	if err := verifyService(); err != nil {
		return err
	}
	return notify(filepath.Base(executablePath), warning.Remaining)
}

func buildWarningToastXML(appName string, remaining time.Duration) ([]byte, error) {
	seconds := remaining / time.Second
	if remaining%time.Second > 0 {
		seconds++
	}

	unit := "Sekunden"
	if seconds == 1 {
		unit = "Sekunde"
	}

	type binding struct {
		Template string   `xml:"template,attr"`
		Text     []string `xml:"text"`
	}
	toast := struct {
		XMLName xml.Name `xml:"toast"`
		Binding binding  `xml:"visual>binding"`
	}{
		Binding: binding{
			Template: "ToastGeneric",
			Text:     []string{appName, fmt.Sprintf("Noch %d %s", seconds, unit)},
		},
	}
	return xml.Marshal(toast)
}

const warningToastScript = `
$ErrorActionPreference = 'Stop'
[Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType=WindowsRuntime] | Out-Null
[Windows.UI.Notifications.ToastNotification, Windows.UI.Notifications, ContentType=WindowsRuntime] | Out-Null
[Windows.Data.Xml.Dom.XmlDocument, Windows.Data.Xml.Dom.XmlDocument, ContentType=WindowsRuntime] | Out-Null

$reader = [System.IO.StreamReader]::new(
    [Console]::OpenStandardInput(), [System.Text.Encoding]::UTF8)
try {
    $xml = [Windows.Data.Xml.Dom.XmlDocument]::new()
    $xml.LoadXml($reader.ReadToEnd())
    $toast = [Windows.UI.Notifications.ToastNotification]::new($xml)
    [Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier('GoScreenTime.SessionHelper').Show($toast)
} finally {
    $reader.Dispose()
}
`

func newWarningToastCommand(ctx context.Context, powershell string, payload []byte) *exec.Cmd {
	cmd := exec.CommandContext(ctx, powershell,
		"-NoProfile", "-NonInteractive", "-Command", warningToastScript)
	cmd.Stdin = bytes.NewReader(payload)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	return cmd
}

func showWarningToast(ctx context.Context, appName string, remaining time.Duration) error {
	payload, err := buildWarningToastXML(appName, remaining)
	if err != nil {
		return fmt.Errorf("build warning toast: %w", err)
	}
	systemDir, err := windows.GetSystemDirectory()
	if err != nil {
		return fmt.Errorf("find Windows system directory: %w", err)
	}
	powershell := filepath.Join(systemDir, "WindowsPowerShell", "v1.0", "powershell.exe")

	toastCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	output, err := newWarningToastCommand(toastCtx, powershell, payload).CombinedOutput()
	if toastCtx.Err() != nil {
		return fmt.Errorf("show warning toast: %w", toastCtx.Err())
	}
	if err != nil {
		return fmt.Errorf("show warning toast: %w: %s", err, bytes.TrimSpace(output))
	}
	return nil
}
