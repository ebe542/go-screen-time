package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strconv"
	"unsafe"

	"golang.org/x/sys/windows"
)

type helperLossSessionToken struct {
	token     windows.Token
	sid       string
	sessionID uint32
	release   func()
}

func startHelperLossCloseInSession(
	ctx context.Context,
	helperPath, childSID string,
	sessionID uint32,
	executablePaths []string,
	queryToken func(uint32) (helperLossSessionToken, error),
	start func(context.Context, windows.Token, string, []string) error,
) error {
	args := []string{
		"close-after-helper-loss",
		"-sid", childSID,
		"-session", strconv.FormatUint(uint64(sessionID), 10),
	}
	for _, path := range executablePaths {
		args = append(args, "-exe", path)
	}
	return startHelperInVerifiedSession(ctx, helperPath, childSID, sessionID, args, queryToken, start)
}

func startHelperInVerifiedSession(
	ctx context.Context,
	helperPath, childSID string,
	sessionID uint32,
	args []string,
	queryToken func(uint32) (helperLossSessionToken, error),
	start func(context.Context, windows.Token, string, []string) error,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if sessionID == 0 || childSID == "" {
		return errors.New("helper-loss close requires a child account and an interactive session")
	}

	sessionToken, err := queryToken(sessionID)
	if err != nil {
		return fmt.Errorf("query user token for session %d: %w", sessionID, err)
	}
	if sessionToken.release != nil {
		defer sessionToken.release()
	}
	if sessionToken.token == 0 || sessionToken.sid != childSID || sessionToken.sessionID != sessionID {
		return fmt.Errorf("user token does not match the requested child and session %d", sessionID)
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	if err := start(ctx, sessionToken.token, helperPath, args); err != nil {
		return fmt.Errorf("start session helper in session %d: %w", sessionID, err)
	}
	return nil
}

func startWindowsHelperLossClose(
	ctx context.Context,
	helperPath, childSID, session string,
	executablePaths []string,
) error {
	sessionID, err := strconv.ParseUint(session, 10, 32)
	if err != nil {
		return fmt.Errorf("parse helper-loss session ID: %w", err)
	}
	return startHelperLossCloseInSession(
		ctx, helperPath, childSID, uint32(sessionID), executablePaths,
		queryHelperLossSessionToken, createSessionHelperProcess,
	)
}

func startWindowsHelperRestart(
	ctx context.Context,
	helperPath, childSID, session, observationPipe string,
) error {
	sessionID, err := strconv.ParseUint(session, 10, 32)
	if err != nil {
		return fmt.Errorf("parse helper restart session ID: %w", err)
	}
	return startHelperRestartInSession(
		ctx, helperPath, childSID, uint32(sessionID), observationPipe,
		queryHelperLossSessionToken, createSessionHelperProcess,
	)
}

func queryHelperLossSessionToken(sessionID uint32) (helperLossSessionToken, error) {
	var token windows.Token
	if err := windows.WTSQueryUserToken(sessionID, &token); err != nil {
		return helperLossSessionToken{}, err
	}

	user, err := token.GetTokenUser()
	if err != nil {
		_ = token.Close()
		return helperLossSessionToken{}, fmt.Errorf("read session token account: %w", err)
	}

	var tokenSessionID, size uint32
	if err := windows.GetTokenInformation(
		token, windows.TokenSessionId,
		(*byte)(unsafe.Pointer(&tokenSessionID)),
		uint32(unsafe.Sizeof(tokenSessionID)), &size,
	); err != nil {
		_ = token.Close()
		return helperLossSessionToken{}, fmt.Errorf("read session token session ID: %w", err)
	}

	return helperLossSessionToken{
		token:     token,
		sid:       user.User.Sid.String(),
		sessionID: tokenSessionID,
		release:   func() { _ = token.Close() },
	}, nil
}

func createSessionHelperProcess(
	ctx context.Context,
	token windows.Token,
	helperPath string,
	args []string,
) error {
	appName, err := windows.UTF16PtrFromString(helperPath)
	if err != nil {
		return fmt.Errorf("encode helper executable path: %w", err)
	}
	commandLine, err := windows.UTF16PtrFromString(
		windows.ComposeCommandLine(append([]string{helperPath}, args...)),
	)
	if err != nil {
		return fmt.Errorf("encode helper command line: %w", err)
	}
	desktop, err := windows.UTF16PtrFromString(`winsta0\default`)
	if err != nil {
		return err
	}

	var environment *uint16
	if err := windows.CreateEnvironmentBlock(&environment, token, false); err != nil {
		return fmt.Errorf("build helper user environment: %w", err)
	}
	defer windows.DestroyEnvironmentBlock(environment)

	startup := windows.StartupInfo{Desktop: desktop}
	startup.Cb = uint32(unsafe.Sizeof(startup))
	var process windows.ProcessInformation

	if err := ctx.Err(); err != nil {
		return err
	}
	if err := windows.CreateProcessAsUser(
		token, appName, commandLine, nil, nil, false,
		windows.CREATE_UNICODE_ENVIRONMENT|windows.CREATE_NO_WINDOW,
		environment, nil, &startup, &process,
	); err != nil {
		return fmt.Errorf("create helper close process: %w", err)
	}

	log.Printf("started session helper: pid=%d args=%q", process.ProcessId, args)

	_ = windows.CloseHandle(process.Thread)
	_ = windows.CloseHandle(process.Process)
	return nil
}

func startHelperRestartInSession(
	ctx context.Context,
	helperPath, childSID string,
	sessionID uint32,
	observationPipe string,
	queryToken func(uint32) (helperLossSessionToken, error),
	start func(context.Context, windows.Token, string, []string) error,
) error {
	return startHelperInVerifiedSession(
		ctx, helperPath, childSID, sessionID,
		[]string{"-pipe", observationPipe, "-headless"}, queryToken, start,
	)
}
