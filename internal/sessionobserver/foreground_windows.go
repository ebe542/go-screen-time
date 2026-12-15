package sessionobserver

import (
	"errors"
	"fmt"
	"runtime"
	"strconv"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32                   = windows.NewLazySystemDLL("user32.dll")
	getForegroundWindow      = user32.NewProc("GetForegroundWindow")
	getWindowThreadProcessID = user32.NewProc("GetWindowThreadProcessId")
	enumWindows              = user32.NewProc("EnumWindows")
	isWindowVisible          = user32.NewProc("IsWindowVisible")

	collectVisibleWindows = windows.NewCallback(func(handle uintptr, handles *[]uintptr) uintptr {
		visible, _, _ := isWindowVisible.Call(handle)
		if visible != 0 {
			*handles = append(*handles, handle)
		}
		return 1
	})
)

// WindowsForegroundSource reads the foreground process in the current desktop.
type WindowsForegroundSource struct {
}

// ForegroundProcess returns the current foreground process.
// A zero result indicates that no stable foreground window was observed.
func (WindowsForegroundSource) ForegroundProcess() (ForegroundProcess, error) {
	window, _, _ := getForegroundWindow.Call()
	if window == 0 {
		return ForegroundProcess{}, nil
	}

	var pid uint32
	thread, _, callErr := getWindowThreadProcessID.Call(window, uintptr(unsafe.Pointer(&pid)))
	if thread == 0 || pid == 0 {
		if callErr == windows.ERROR_SUCCESS {
			return ForegroundProcess{}, errors.New("foreground window has no process ID")
		}
		return ForegroundProcess{}, fmt.Errorf("get foreground window process ID: %w", callErr)
	}

	process, err := foregroundProcessForPID(pid)
	if err != nil {
		return ForegroundProcess{}, err
	}

	currentWindow, _, _ := getForegroundWindow.Call()
	if currentWindow != window {
		return ForegroundProcess{}, nil
	}
	if process.Target.ProcessCreatedAt != 0 {
		process.Target.Handle = window
	}
	return process, nil
}

func foregroundProcessForPID(pid uint32) (ForegroundProcess, error) {
	if pid == 0 {
		return ForegroundProcess{}, errors.New("process ID must be nonzero")
	}

	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ForegroundProcess{}, fmt.Errorf("open process %d: %w", pid, err)
	}
	defer windows.CloseHandle(process)

	buffer := make([]uint16, 32768)
	size := uint32(len(buffer))
	if err := windows.QueryFullProcessImageName(process, 0, &buffer[0], &size); err != nil {
		return ForegroundProcess{}, fmt.Errorf("read image path for process %d: %w", pid, err)
	}

	var token windows.Token
	if err := windows.OpenProcessToken(process, windows.TOKEN_QUERY, &token); err != nil {
		return ForegroundProcess{}, fmt.Errorf("open token for process %d: %w", pid, err)
	}
	defer token.Close()

	user, err := token.GetTokenUser()
	if err != nil {
		return ForegroundProcess{}, fmt.Errorf("read user SID for process %d: %w", pid, err)
	}

	sessionID, err := sessionIDFromToken(token)
	if err != nil {
		return ForegroundProcess{}, fmt.Errorf("read session ID for process %d: %w", pid, err)
	}

	var target WindowTarget
	var created, exited, kernel, userTime windows.Filetime
	if err := windows.GetProcessTimes(process, &created, &exited, &kernel, &userTime); err == nil {
		target = WindowTarget{
			PID:              pid,
			ProcessCreatedAt: uint64(created.HighDateTime)<<32 | uint64(created.LowDateTime),
		}
	}

	return ForegroundProcess{
		SessionID:      strconv.FormatUint(uint64(sessionID), 10),
		SID:            user.User.Sid.String(),
		ExecutablePath: windows.UTF16ToString(buffer[:size]),
		Target:         target,
	}, nil
}

// InspectWindowProcess returns the process identity for a window.
// A zero result indicates that the window disappeared or has no stable owner.
func InspectWindowProcess(handle uintptr) (ForegroundProcess, error) {
	if handle == 0 {
		return ForegroundProcess{}, nil
	}

	var pid uint32
	thread, _, _ := getWindowThreadProcessID.Call(handle, uintptr(unsafe.Pointer(&pid)))
	if thread == 0 || pid == 0 {
		return ForegroundProcess{}, nil
	}

	process, err := foregroundProcessForPID(pid)
	if !WindowStillBelongsToProcess(WindowTarget{Handle: handle, PID: pid}) {
		return ForegroundProcess{}, nil
	}
	if err != nil {
		return ForegroundProcess{}, err
	}
	if process.Target.ProcessCreatedAt == 0 {
		return ForegroundProcess{}, nil
	}

	process.Target.Handle = handle
	return process, nil
}

// ListVisibleWindowProcesses lists visible top-level windows with a stable owner.
func ListVisibleWindowProcesses() ([]ForegroundProcess, error) {
	var handles []uintptr
	ok, _, err := enumWindows.Call(collectVisibleWindows, uintptr(unsafe.Pointer(&handles)))
	runtime.KeepAlive(&handles)
	if ok == 0 {
		return nil, fmt.Errorf("enumerate visible windows: %w", err)
	}

	processes := make([]ForegroundProcess, 0, len(handles))
	for _, handle := range handles {
		process, err := InspectWindowProcess(handle)
		if err != nil || process.Target.Handle == 0 {
			continue
		}
		processes = append(processes, process)
	}
	return processes, nil
}
