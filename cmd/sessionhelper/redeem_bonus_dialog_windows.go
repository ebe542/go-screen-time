package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"unsafe"

	"golang.org/x/sys/windows"
)

func runRedeemBonusWithDialog(
	ctx context.Context,
	args []string,
	dial func(context.Context, string) (bonusPipeClient, error),
	show func(message string, isError bool) error,
) error {
	err := runRedeemBonus(ctx, args, io.Discard, dial)
	if err != nil {
		return errors.Join(err, show(err.Error(), true))
	}
	return show("Bonus redeemed.", false)
}

var bonusMessageBox = windows.NewLazySystemDLL("user32.dll").NewProc("MessageBoxW")

func showBonusDialog(message string, isError bool) error {
	const (
		mbIconError       = 0x00000010
		mbIconInformation = 0x00000040
		mbSetForeground   = 0x00010000
	)

	text, err := windows.UTF16PtrFromString(message)
	if err != nil {
		return err
	}
	title, err := windows.UTF16PtrFromString("GoScreenTime")
	if err != nil {
		return err
	}
	flags := uintptr(mbSetForeground | mbIconInformation)
	if isError {
		flags = mbSetForeground | mbIconError
	}
	result, _, callErr := bonusMessageBox.Call(
		0, uintptr(unsafe.Pointer(text)), uintptr(unsafe.Pointer(title)), flags,
	)
	if result == 0 {
		return fmt.Errorf("show bonus result: %w", callErr)
	}
	return nil
}
