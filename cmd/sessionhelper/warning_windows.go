package main

import (
	"context"
	"encoding/xml"
	"fmt"
	"path/filepath"
	"time"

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

func showWarningToast(ctx context.Context, appName string, remaining time.Duration) error {
	return deliverWarningToast(ctx, appName, remaining, showNativeWarningToast)
}

func deliverWarningToast(
	ctx context.Context,
	appName string,
	remaining time.Duration,
	show func(context.Context, string, []byte) error,
) error {
	payload, err := buildWarningToastXML(appName, remaining)
	if err != nil {
		return fmt.Errorf("build warning toast: %w", err)
	}

	toastCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	err = show(toastCtx, "GoScreenTime.SessionHelper", payload)
	if ctxErr := toastCtx.Err(); ctxErr != nil {
		return fmt.Errorf("show warning toast: %w", ctxErr)
	}
	if err != nil {
		return fmt.Errorf("show warning toast: %w", err)
	}
	return nil
}
