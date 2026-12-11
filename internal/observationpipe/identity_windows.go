package observationpipe

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strconv"
	"unsafe"

	"golang.org/x/sys/windows"
)

var impersonatePipeClient = windows.NewLazySystemDLL("advapi32.dll").
	NewProc("ImpersonateNamedPipeClient")

var getNamedPipeServerProcessID = windows.NewLazySystemDLL("kernel32.dll").
	NewProc("GetNamedPipeServerProcessId")

// ServerPID returns the Windows process ID of the connected pipe server.
func (s *Sender) ServerPID() (uint32, error) {
	conn, ok := s.conn.(interface{ Fd() uintptr })
	if !ok {
		return 0, errors.New("pipe handle unavailable")
	}

	var pid uint32
	okResult, _, err := getNamedPipeServerProcessID.Call(conn.Fd(), uintptr(unsafe.Pointer(&pid)))
	if okResult == 0 {
		return 0, err
	}
	return pid, nil
}

func readPipePeer(handle windows.Handle) (PeerIdentity, error) {
	var peer PeerIdentity
	err := withPipeClientToken(handle, func(token windows.Token) error {
		var err error
		peer, err = readPipePeerIdentity(token)
		return err
	})
	if err != nil {
		return PeerIdentity{}, err
	}
	return peer, nil
}

func withPipeClientToken(handle windows.Handle, check func(windows.Token) error) error {
	done := make(chan error, 1)
	go func() {
		done <- withPipeClientTokenOnThread(handle, check)
	}()
	return <-done
}

func withPipeClientTokenOnThread(
	handle windows.Handle,
	check func(windows.Token) error,
) (err error) {
	runtime.LockOSThread()
	canUnlock := true
	defer func() {
		if canUnlock {
			runtime.UnlockOSThread()
		}
	}()

	ok, _, callErr := impersonatePipeClient.Call(uintptr(handle))
	if ok == 0 {
		return fmt.Errorf("identify named-pipe client: %w", callErr)
	}

	canUnlock = false
	defer func() {
		if revertErr := windows.RevertToSelf(); revertErr != nil {
			err = errors.Join(err, fmt.Errorf("revert pipe client identity: %w", revertErr))
			return
		}
		canUnlock = true
	}()

	var token windows.Token
	if err := windows.OpenThreadToken(windows.CurrentThread(), windows.TOKEN_QUERY, true, &token); err != nil {
		return fmt.Errorf("open pipe client token: %w", err)
	}
	defer token.Close()

	return check(token)
}

func readPipePeerIdentity(token windows.Token) (PeerIdentity, error) {
	user, err := token.GetTokenUser()
	if err != nil {
		return PeerIdentity{}, fmt.Errorf("read pipe client SID: %w", err)
	}

	var sessionID, returned uint32
	size := uint32(unsafe.Sizeof(sessionID))
	if err := windows.GetTokenInformation(
		token,
		windows.TokenSessionId,
		(*byte)(unsafe.Pointer(&sessionID)),
		size,
		&returned,
	); err != nil {
		return PeerIdentity{}, fmt.Errorf("read pipe client session ID: %w", err)
	}
	if returned != size {
		return PeerIdentity{}, errors.New("unexpected pipe client session ID size")
	}

	return PeerIdentity{
		SID:       user.User.Sid.String(),
		SessionID: strconv.FormatUint(uint64(sessionID), 10),
	}, nil
}

func tokenHasEnabledServiceSID(groups []windows.SIDAndAttributes, serviceSID *windows.SID) bool {
	if serviceSID == nil {
		return false
	}

	for _, group := range groups {
		if group.Sid == nil ||
			group.Attributes&windows.SE_GROUP_ENABLED == 0 ||
			group.Attributes&windows.SE_GROUP_USE_FOR_DENY_ONLY != 0 {
			continue
		}
		if group.Sid.Equals(serviceSID) {
			return true
		}
	}

	return false
}

func (r *Receiver) readLaunchPolicyFrame(ctx context.Context, serviceSID *windows.SID) ([]byte, error) {
	payload, err := readFrame(ctx, r.conn)
	if err != nil {
		return nil, err
	}

	handle, ok := r.conn.(interface{ Fd() uintptr })
	if !ok {
		return nil, errors.New("pipe handle unavailable")
	}

	err = withPipeClientToken(windows.Handle(handle.Fd()), func(token windows.Token) error {
		groups, err := token.GetTokenGroups()
		if err != nil {
			return fmt.Errorf("read pipe client token groups: %w", err)
		}
		if !tokenHasEnabledServiceSID(groups.AllGroups(), serviceSID) {
			return errors.New("pipe client token is missing the required enabled service SID")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return payload, nil
}
