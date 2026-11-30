package sessionobserver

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
