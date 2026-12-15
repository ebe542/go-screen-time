package sessionobserver

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

var _ ForegroundSource = WindowsForegroundSource{}

func TestListVisibleWindowProcessesFindsCurrentProcessWindow(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	const wsVisiblePopup = 0x90000000
	class, err := windows.UTF16PtrFromString("STATIC")
	if err != nil {
		t.Fatal(err)
	}
	handle, _, callErr := createWindow.Call(0, uintptr(unsafe.Pointer(class)), 0, wsVisiblePopup,
		0, 0, 100, 100, 0, 0, 0, 0)
	if handle == 0 {
		t.Fatalf("create visible test window: %v", callErr)
	}
	defer func() {
		if handle != 0 {
			destroyWindow.Call(handle)
		}
	}()
	window, err := InspectWindowProcess(handle)
	if err != nil {
		t.Fatal(err)
	}
	want, err := foregroundProcessForPID(uint32(os.Getpid()))
	if err != nil {
		t.Fatal(err)
	}
	want.Target.Handle = handle
	if window != want {
		t.Fatalf("window process = %+v, want %+v", window, want)
	}

	all, err := ListVisibleWindowProcesses()
	if err != nil {
		t.Fatal(err)
	}
	for _, current := range all {
		if current == want {
			if result, _, callErr := destroyWindow.Call(handle); result == 0 {
				t.Fatalf("destroy test window: %v", callErr)
			}
			handle = 0
			gone, err := InspectWindowProcess(want.Target.Handle)
			if err != nil || gone != (ForegroundProcess{}) {
				t.Errorf("destroyed window = %+v, error = %v, want no target", gone, err)
			}
			return
		}
	}
	t.Errorf("visible window %d did not appear in enumeration", handle)
}

func TestInspectWindowForCloseDetectsOwnedModalDialog(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	const wsPopup = 0x80000000
	const wsDisabled = 0x08000000
	class, err := windows.UTF16PtrFromString("STATIC")
	if err != nil {
		t.Fatal(err)
	}
	newWindow := func(style, owner uintptr) uintptr {
		t.Helper()
		handle, _, callErr := createWindow.Call(0, uintptr(unsafe.Pointer(class)), 0, style,
			0, 0, 100, 100, owner, 0, 0, 0)
		if handle == 0 {
			t.Fatalf("create test window: %v", callErr)
		}
		return handle
	}
	mainHandle := newWindow(wsPopup|wsDisabled, 0)
	defer destroyWindow.Call(mainHandle)
	dialogHandle := newWindow(wsPopup, mainHandle)
	defer destroyWindow.Call(dialogHandle)
	otherHandle := newWindow(wsPopup, 0)
	defer destroyWindow.Call(otherHandle)
	modelessHandle := newWindow(wsPopup, otherHandle)
	defer destroyWindow.Call(modelessHandle)

	process, err := foregroundProcessForPID(uint32(os.Getpid()))
	if err != nil {
		t.Fatal(err)
	}
	target := func(handle uintptr) WindowTarget {
		window := process.Target
		window.Handle = handle
		return window
	}
	for _, tt := range []struct {
		name   string
		window uintptr
		owner  uintptr
		modal  bool
	}{
		{"modal dialog", dialogHandle, mainHandle, true},
		{"disabled main window", mainHandle, mainHandle, true},
		{"independent window", otherHandle, otherHandle, false},
		{"modeless popup", modelessHandle, modelessHandle, false},
	} {
		owner, modal, err := InspectWindowForClose(target(tt.window))
		if err != nil || modal != tt.modal || !owner.Matches(target(tt.owner)) {
			t.Errorf("%s: owner = %+v, modal = %t, error = %v, want owner %+v and modal = %t",
				tt.name, owner, modal, err, target(tt.owner), tt.modal)
		}
	}

	closedHandle := newWindow(wsPopup, 0)
	closedTarget := target(closedHandle)
	if !WindowStillBelongsToProcess(closedTarget) {
		t.Error("the open window was not found in the current process")
	}
	if result, _, callErr := destroyWindow.Call(closedHandle); result == 0 {
		t.Fatalf("destroy test window: %v", callErr)
	}
	if WindowStillBelongsToProcess(closedTarget) {
		t.Error("the destroyed window was still found in the current process")
	}
}

func TestForegroundProcessForPIDReadsCurrentProcess(t *testing.T) {
	pid := uint32(os.Getpid())

	got, err := foregroundProcessForPID(pid)
	if err != nil {
		t.Fatalf("read test process %d: %v", pid, err)
	}

	wantPath, err := os.Executable()
	if err != nil {
		t.Fatalf("get test executable path: %v", err)
	}
	if !strings.EqualFold(filepath.Clean(got.ExecutablePath), filepath.Clean(wantPath)) {
		t.Errorf("executable path = %q, want %q", got.ExecutablePath, wantPath)
	}

	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatalf("get test process user: %v", err)
	}
	if wantSID := user.User.Sid.String(); got.SID != wantSID {
		t.Errorf("SID = %q, want %q", got.SID, wantSID)
	}

	var sessionID uint32
	if err := windows.ProcessIdToSessionId(pid, &sessionID); err != nil {
		t.Fatalf("get test process session ID: %v", err)
	}
	if wantSessionID := strconv.FormatUint(uint64(sessionID), 10); got.SessionID != wantSessionID {
		t.Errorf("session ID = %q, want %q", got.SessionID, wantSessionID)
	}

	var created, exited, kernel, userTime windows.Filetime
	if err := windows.GetProcessTimes(windows.CurrentProcess(), &created, &exited, &kernel, &userTime); err != nil {
		t.Fatalf("read test process creation time: %v", err)
	}
	wantTarget := WindowTarget{
		PID:              pid,
		ProcessCreatedAt: uint64(created.HighDateTime)<<32 | uint64(created.LowDateTime),
	}
	if got.Target != wantTarget {
		t.Errorf("process target = %+v, want %+v", got.Target, wantTarget)
	}
}

func TestForegroundProcessForPIDRejectsZero(t *testing.T) {
	got, err := foregroundProcessForPID(0)
	if err == nil {
		t.Fatal("reading process ID zero succeeded")
	}
	if got != (ForegroundProcess{}) {
		t.Errorf("failed process lookup returned %+v, want zero value", got)
	}
}
