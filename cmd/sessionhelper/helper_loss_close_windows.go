package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ebe542/go-screen-time/internal/sessionobserver"
)

func runHelperLossClose(
	expected, current sessionobserver.SessionSnapshot,
	executablePaths []string,
	enumerate func() ([]sessionobserver.ForegroundProcess, error),
	requestClose func(sessionobserver.ForegroundProcess) error,
) error {
	if expected.ID == "" || expected.SID == "" ||
		current.ID != expected.ID || current.SID != expected.SID {
		return errors.New("helper-loss close requires the expected account and session")
	}
	if len(executablePaths) == 0 {
		return nil
	}

	paths := make([]string, 0, len(executablePaths))
	for _, path := range executablePaths {
		if !filepath.IsAbs(path) {
			return fmt.Errorf("helper-loss close requires an absolute executable path: %q", path)
		}
		paths = append(paths, filepath.Clean(path))
	}

	windows, err := enumerate()
	if err != nil {
		return fmt.Errorf("enumerate windows after helper loss: %w", err)
	}

	var closeErrors []error
	for _, window := range windows {
		if window.SessionID != expected.ID || window.SID != expected.SID ||
			!window.Target.Matches(window.Target) {
			continue
		}

		path := filepath.Clean(window.ExecutablePath)
		if !slices.ContainsFunc(paths, func(allowed string) bool {
			return strings.EqualFold(allowed, path)
		}) {
			continue
		}

		if err := requestClose(window); err != nil {
			closeErrors = append(closeErrors, fmt.Errorf("request close for PID %d: %w", window.Target.PID, err))
		}
	}
	return errors.Join(closeErrors...)
}

func requestHelperLossWindowClose(
	observed sessionobserver.ForegroundProcess,
	inspect func(uintptr) (sessionobserver.ForegroundProcess, error),
	postClose func(uintptr) error,
) error {
	if !observed.Target.Matches(observed.Target) {
		return errors.New("invalid helper-loss close target")
	}

	current, err := inspect(observed.Target.Handle)
	if err != nil {
		return fmt.Errorf("recheck helper-loss close target: %w", err)
	}

	if !observed.Target.Matches(current.Target) ||
		current.SID != observed.SID ||
		current.SessionID != observed.SessionID ||
		!strings.EqualFold(filepath.Clean(current.ExecutablePath), filepath.Clean(observed.ExecutablePath)) {
		return nil
	}

	return postClose(current.Target.Handle)
}

func runHelperLossCloseCommand(
	args []string,
	readIdentity func() (sessionobserver.SessionSnapshot, error),
	enumerate func() ([]sessionobserver.ForegroundProcess, error),
	requestClose func(sessionobserver.ForegroundProcess) error,
) error {
	flags := flag.NewFlagSet("close-after-helper-loss", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	sid := flags.String("sid", "", "expected Windows account SID")
	sessionID := flags.String("session", "", "expected Windows session ID")

	var paths []string
	flags.Func("exe", "absolute executable path to close; repeat for multiple apps", func(path string) error {
		if !filepath.IsAbs(path) {
			return fmt.Errorf("expected an absolute executable path: %q", path)
		}
		paths = append(paths, path)
		return nil
	})

	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *sid == "" || *sessionID == "" || len(paths) == 0 {
		return errors.New("close-after-helper-loss requires -sid, -session, and at least one -exe")
	}

	current, err := readIdentity()
	if err != nil {
		return fmt.Errorf("read helper-loss close identity: %w", err)
	}

	expected := sessionobserver.SessionSnapshot{ID: *sessionID, SID: *sid}
	return runHelperLossClose(expected, current, paths, enumerate, requestClose)
}
