package main

import (
	"slices"
	"testing"

	"github.com/ebe542/go-screen-time/internal/sessionobserver"
)

func TestRunHelperLossCloseCommand(t *testing.T) {
	const child = "S-1-5-21-100-200-300-1001"
	const gamePath = `C:\Games\game.exe`
	const otherGamePath = `C:\Games\other game.exe`
	expected := sessionobserver.SessionSnapshot{ID: "12", SID: child}
	validArgs := []string{"-sid", child, "-session", "12", "-exe", gamePath, "-exe", otherGamePath}
	for _, tt := range []struct {
		name        string
		args        []string
		session     sessionobserver.SessionSnapshot
		wantErr     bool
		wantInspect bool
	}{
		{name: "runs once with matching identity", args: validArgs, session: expected, wantInspect: true},
		{name: "missing account", args: []string{"-session", "12", "-exe", gamePath}, wantErr: true},
		{name: "missing session", args: []string{"-sid", child, "-exe", gamePath}, wantErr: true},
		{name: "missing executable", args: []string{"-sid", child, "-session", "12"}, wantErr: true},
		{name: "relative executable", args: []string{"-sid", child, "-session", "12", "-exe", "game.exe"}, wantErr: true},
		{name: "extra argument", args: append(slices.Clone(validArgs), "other"), wantErr: true},
		{name: "wrong session", args: validArgs, session: sessionobserver.SessionSnapshot{ID: "13", SID: child}, wantErr: true, wantInspect: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			reads, scans := 0, 0
			var closed []string
			err := runHelperLossCloseCommand(tt.args,
				func() (sessionobserver.SessionSnapshot, error) {
					reads++
					return tt.session, nil
				},
				func() ([]sessionobserver.ForegroundProcess, error) {
					scans++
					return []sessionobserver.ForegroundProcess{
						{SID: child, SessionID: "12", ExecutablePath: gamePath,
							Target: sessionobserver.WindowTarget{Handle: 1, PID: 101, ProcessCreatedAt: 1001}},
						{SID: child, SessionID: "12", ExecutablePath: otherGamePath,
							Target: sessionobserver.WindowTarget{Handle: 2, PID: 102, ProcessCreatedAt: 1002}},
					}, nil
				},
				func(window sessionobserver.ForegroundProcess) error {
					closed = append(closed, window.ExecutablePath)
					return nil
				})
			if (err != nil) != tt.wantErr || (reads == 1) != tt.wantInspect || reads > 1 {
				t.Fatalf("error = %v, identity reads = %d, want error = %t and identity read = %t", err, reads, tt.wantErr, tt.wantInspect)
			}
			if tt.wantErr {
				if scans != 0 || len(closed) != 0 {
					t.Errorf("rejected command scanned %d times and closed %v", scans, closed)
				}
			} else if scans != 1 || !slices.Equal(closed, []string{gamePath, otherGamePath}) {
				t.Errorf("scans = %d, closed = %v, want one scan and both executables", scans, closed)
			}
		})
	}
}

func TestRequestHelperLossWindowCloseRevalidatesTarget(t *testing.T) {
	window := sessionobserver.ForegroundProcess{
		SessionID: "12", SID: "S-1-5-21-100-200-300-1001",
		ExecutablePath: `C:\Games\game.exe`,
		Target:         sessionobserver.WindowTarget{Handle: 1, PID: 101, ProcessCreatedAt: 1001},
	}

	for _, tt := range []struct {
		name   string
		change func(*sessionobserver.ForegroundProcess)
		close  bool
	}{
		{name: "same target", close: true},
		{name: "different path casing", change: func(p *sessionobserver.ForegroundProcess) {
			p.ExecutablePath = `c:\games\GAME.exe`
		}, close: true},
		{name: "window disappeared", change: func(p *sessionobserver.ForegroundProcess) {
			*p = sessionobserver.ForegroundProcess{}
		}},
		{name: "window reused by another process", change: func(p *sessionobserver.ForegroundProcess) { p.Target.PID++ }},
		{name: "process ID reused", change: func(p *sessionobserver.ForegroundProcess) { p.Target.ProcessCreatedAt++ }},
		{name: "account changed", change: func(p *sessionobserver.ForegroundProcess) { p.SID += "0" }},
		{name: "session changed", change: func(p *sessionobserver.ForegroundProcess) { p.SessionID = "13" }},
		{name: "executable changed", change: func(p *sessionobserver.ForegroundProcess) {
			p.ExecutablePath = `C:\School\writer.exe`
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			current := window
			if tt.change != nil {
				tt.change(&current)
			}
			var closed []uintptr
			err := requestHelperLossWindowClose(window,
				func(handle uintptr) (sessionobserver.ForegroundProcess, error) {
					if handle != window.Target.Handle {
						t.Errorf("inspect handle = %d, want %d", handle, window.Target.Handle)
					}
					return current, nil
				},
				func(handle uintptr) error {
					closed = append(closed, handle)
					return nil
				})
			var want []uintptr
			if tt.close {
				want = []uintptr{window.Target.Handle}
			}
			if err != nil || !slices.Equal(closed, want) {
				t.Errorf("close requests = %v, error = %v, want %v", closed, err, want)
			}
		})
	}
}

func TestRunHelperLossClose(t *testing.T) {
	const child = "S-1-5-21-100-200-300-1001"
	const otherChild = "S-1-5-21-100-200-300-1002"
	const gamePath = `C:\Games\game.exe`
	expected := sessionobserver.SessionSnapshot{ID: "12", SID: child}
	game := sessionobserver.ForegroundProcess{
		SessionID: "12", SID: child, ExecutablePath: `c:\games\GAME.exe`,
		Target: sessionobserver.WindowTarget{Handle: 1, PID: 101, ProcessCreatedAt: 1001},
	}
	windows := []sessionobserver.ForegroundProcess{
		game,
		{SessionID: "12", SID: child, ExecutablePath: `C:\School\writer.exe`,
			Target: sessionobserver.WindowTarget{Handle: 2, PID: 102, ProcessCreatedAt: 1002}},
		{SessionID: "13", SID: child, ExecutablePath: gamePath,
			Target: sessionobserver.WindowTarget{Handle: 3, PID: 103, ProcessCreatedAt: 1003}},
		{SessionID: "12", SID: otherChild, ExecutablePath: gamePath,
			Target: sessionobserver.WindowTarget{Handle: 4, PID: 104, ProcessCreatedAt: 1004}},
		{SessionID: "12", SID: child, ExecutablePath: gamePath,
			Target: sessionobserver.WindowTarget{Handle: 5, PID: 105}},
	}

	for _, tt := range []struct {
		name    string
		current sessionobserver.SessionSnapshot
		wantErr bool
	}{
		{name: "matching account and session", current: expected},
		{name: "different account", current: sessionobserver.SessionSnapshot{ID: "12", SID: otherChild}, wantErr: true},
		{name: "different session", current: sessionobserver.SessionSnapshot{ID: "13", SID: child}, wantErr: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			scans := 0
			var closed []sessionobserver.ForegroundProcess
			err := runHelperLossClose(expected, tt.current, []string{gamePath},
				func() ([]sessionobserver.ForegroundProcess, error) {
					scans++
					return windows, nil
				},
				func(window sessionobserver.ForegroundProcess) error {
					closed = append(closed, window)
					return nil
				})
			if tt.wantErr {
				if err == nil || scans != 0 || len(closed) != 0 {
					t.Fatalf("error = %v, scans = %d, close requests = %+v, want rejection before scanning", err, scans, closed)
				}
				return
			}
			if err != nil || scans != 1 || !slices.Equal(closed, []sessionobserver.ForegroundProcess{game}) {
				t.Fatalf("error = %v, scans = %d, close requests = %+v, want only %+v", err, scans, closed, game)
			}
		})
	}
}
