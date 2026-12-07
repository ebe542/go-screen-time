package sessionobserver

import (
	"errors"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// RequestWindowClose posts a normal close request to a window.
func RequestWindowClose(handle uintptr) error {
	if handle == 0 {
		return errors.New("window handle is required")
	}
	ok, _, err := postWindowMessage.Call(handle, windowsMessageClose, 0, 0)
	if ok == 0 {
		return fmt.Errorf("post WM_CLOSE: %w", err)
	}
	return nil
}

const windowsGetWindowOwner = 4 // GW_OWNER

var (
	getWindowForClose = user32.NewProc("GetWindow")
	isWindowEnabled   = user32.NewProc("IsWindowEnabled")
)

// InspectWindowForClose returns the window to track and whether a modal
// dialog is currently in front of it.
func InspectWindowForClose(window WindowTarget) (WindowTarget, bool, error) {
	if !window.Matches(window) {
		return WindowTarget{}, false, errors.New("invalid close target")
	}

	enabled, _, _ := isWindowEnabled.Call(window.Handle)
	if enabled == 0 {
		return window, true, nil
	}

	ownerHandle, _, _ := getWindowForClose.Call(window.Handle, windowsGetWindowOwner)
	if ownerHandle == 0 {
		return window, false, nil
	}

	var ownerPID uint32
	thread, _, callErr := getWindowThreadProcessID.Call(
		ownerHandle, uintptr(unsafe.Pointer(&ownerPID)),
	)
	if thread == 0 || ownerPID == 0 {
		if callErr == windows.ERROR_SUCCESS {
			return WindowTarget{}, false, errors.New("close target owner has no process ID")
		}
		return WindowTarget{}, false, fmt.Errorf("read close target owner process ID: %w", callErr)
	}
	if ownerPID != window.PID {
		return window, false, nil
	}

	enabled, _, _ = isWindowEnabled.Call(ownerHandle)
	if enabled != 0 {
		return window, false, nil
	}

	owner := window
	owner.Handle = ownerHandle
	return owner, true, nil
}

// WindowStillBelongsToProcess checks a handle against the PID of a process
// instance that the caller has already verified.
func WindowStillBelongsToProcess(window WindowTarget) bool {
	var pid uint32
	thread, _, _ := getWindowThreadProcessID.Call(window.Handle, uintptr(unsafe.Pointer(&pid)))
	return thread != 0 && pid != 0 && pid == window.PID
}
