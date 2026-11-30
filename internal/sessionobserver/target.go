package sessionobserver

import (
	"errors"
	"fmt"
)

// WindowTarget identifies a window and the process instance that owns it.
type WindowTarget struct {
	Handle           uintptr
	PID              uint32
	ProcessCreatedAt uint64
}

// Matches reports whether current identifies the same window and process instance.
func (observed WindowTarget) Matches(current WindowTarget) bool {
	return observed.Handle != 0 && observed.PID != 0 && observed.ProcessCreatedAt != 0 &&
		observed == current
}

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
