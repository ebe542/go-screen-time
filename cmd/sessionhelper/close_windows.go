package main

import (
	"github.com/ebe542/go-screen-time/internal/managedapps"
	"github.com/ebe542/go-screen-time/internal/sessionobserver"
)

func closeBlockedWindow(
	access managedapps.AccessDecision,
	observed sessionobserver.WindowTarget,
	verifyService func() error,
	readForeground func() (sessionobserver.WindowTarget, error),
	requestClose func(uintptr) error,
) error {
	if access != managedapps.AccessBlocked {
		return nil
	}
	if err := verifyService(); err != nil {
		return err
	}

	current, err := readForeground()
	if err != nil {
		return err
	}
	if !observed.Matches(current) {
		return nil
	}

	return requestClose(observed.Handle)
}
