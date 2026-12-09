package observationservice

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestLoadLaunchControlBaseline(t *testing.T) {
	for _, tt := range []struct {
		name string
		json string
		want []string
	}{
		{name: "baseline paths", json: `["%WINDIR%\\explorer.exe","C:\\Program Files\\GoScreenTime\\sessionhelper.exe"]`,
			want: []string{`%WINDIR%\explorer.exe`, `C:\Program Files\GoScreenTime\sessionhelper.exe`}},
		{name: "empty baseline", json: `[]`},
		{name: "null baseline", json: `null`},
		{name: "wildcard path", json: `["%WINDIR%\\*"]`},
		{name: "relative path", json: `["System32\\dwm.exe"]`},
		{name: "parent directory", json: `["%WINDIR%\\..\\Users\\Public\\test.exe"]`},
		{name: "second JSON document", json: `["%WINDIR%\\explorer.exe"] []`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			paths, err := loadLaunchControlBaseline(strings.NewReader(tt.json))
			if tt.want == nil {
				if err == nil {
					t.Errorf("accepted invalid baseline: %v", paths)
				}
				return
			}
			if err != nil || !slices.Equal(paths, tt.want) {
				t.Errorf("baseline = (%v, %v), want %v", paths, err, tt.want)
			}
		})
	}
}

func TestCheckLaunchControlVMRequiresElevatedHyperVGuest(t *testing.T) {
	checkFailure := errors.New("test environment check failed")
	for _, tt := range []struct {
		name string
		out  string
		err  error
		ok   bool
	}{
		{name: "elevated guest", out: "True", ok: true},
		{name: "other environment", out: "False"},
		{name: "missing verdict"},
		{name: "query failed", err: checkFailure},
	} {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			backend := newWindowsLaunchPolicyBackend(t.TempDir(),
				func(_ context.Context, executable string, args, _ []string) ([]byte, error) {
					calls++
					command := strings.Join(args, " ")
					if executable != "powershell.exe" || !strings.Contains(command, "Win32_ComputerSystem") ||
						!strings.Contains(command, "IsInRole") {
						t.Errorf("unexpected validation command: %s %s", executable, command)
					}
					return []byte(tt.out), tt.err
				})
			err := checkLaunchControlVM(context.Background(), backend)
			if (err == nil) != tt.ok || (tt.err != nil && !errors.Is(err, tt.err)) || calls != 1 {
				t.Errorf("check error = %v, calls = %d, want success = %t and one call", err, calls, tt.ok)
			}
		})
	}
}
