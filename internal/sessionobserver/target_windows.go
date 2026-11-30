package sessionobserver

import (
	"errors"
	"fmt"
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
