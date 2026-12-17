package projecttool

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestWindowsInstallerValidatesSourcesBeforeWriting(t *testing.T) {
	script, err := filepath.Abs(filepath.Join("..", "..", "install.ps1"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name        string
		missingFile string
		invalidJSON string
		brokerJSON  string
		wantError   string
	}{
		{name: "valid sources"},
		{name: "missing service executable", missingFile: "screentimed.exe", wantError: "screentimed.exe"},
		{name: "missing helper executable", missingFile: "sessionhelper.exe", wantError: "sessionhelper.exe"},
		{name: "missing observer config", missingFile: "profiles.json", wantError: "profiles.json"},
		{name: "missing broker config", missingFile: "broker.json", wantError: "broker.json"},
		{name: "malformed observer config", invalidJSON: "profiles.json", wantError: "profiles.json"},
		{name: "malformed broker config", invalidJSON: "broker.json", wantError: "broker.json"},
		{
			name:       "broker baseline contains an object",
			brokerJSON: `{"baseline":[{"value":"%WINDIR%\\explorer.exe"}],"children":[]}`,
			wantError:  "broker.json",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			source := t.TempDir()
			for name, content := range map[string]string{
				"screentimed.exe":   "test service executable",
				"sessionhelper.exe": "test helper executable",
				"profiles.json":     `{"children":[{"sid":"S-1-5-21-100-200-300-1001","apps":[]}]}`,
				"broker.json":       `{"baseline":["%WINDIR%\\explorer.exe"],"children":[{"sid":"S-1-5-21-100-200-300-1001","apps":[]}]}`,
			} {
				if name == tt.missingFile {
					continue
				}
				if name == tt.invalidJSON {
					content = "{"
				}
				if name == "broker.json" && tt.brokerJSON != "" {
					content = tt.brokerJSON
				}
				if err := os.WriteFile(filepath.Join(source, name), []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			target := t.TempDir()
			programData := filepath.Join(target, "program-data")
			programFiles := filepath.Join(target, "program-files")
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive",
				"-ExecutionPolicy", "Bypass", "-File", script, "-ValidateOnly", "-SourceDirectory", source)
			cmd.Env = append(cmd.Environ(), "ProgramData="+programData, "ProgramFiles="+programFiles)
			output, err := cmd.CombinedOutput()
			if tt.wantError == "" {
				if err != nil {
					t.Errorf("validate sources: %v\n%s", err, output)
				}
			} else if err == nil || !strings.Contains(strings.ToLower(string(output)), tt.wantError) {
				t.Errorf("validation error = %v, output = %q, want error naming %s", err, output, tt.wantError)
			}
			if entries, err := os.ReadDir(target); err != nil || len(entries) != 0 {
				t.Errorf("validation changed target directory: entries = %v, error = %v", entries, err)
			}
			if err := ctx.Err(); errors.Is(err, context.DeadlineExceeded) {
				t.Error("installer source validation timed out")
			}
		})
	}
}

func TestWindowsInstallerServicePlan(t *testing.T) {
	script, err := filepath.Abs(filepath.Join("..", "..", "install.ps1"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "powershell.exe",
		"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", script, "-Plan")
	data, err := cmd.Output()
	if err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			t.Fatalf("read install plan: %v\n%s", err, exit.Stderr)
		}
		t.Fatalf("read install plan: %v", err)
	}

	type service struct {
		Name       string   `json:"name"`
		Account    string   `json:"account"`
		Startup    string   `json:"startup"`
		DependsOn  []string `json:"depends_on"`
		Arguments  []string `json:"arguments"`
		Restart    bool     `json:"restart_on_failure"`
		ServiceSID string   `json:"service_sid_type"`
	}
	var plan struct {
		Services []service `json:"services"`
	}
	if err := json.Unmarshal(data, &plan); err != nil {
		t.Fatalf("decode install plan: %v\n%s", err, data)
	}
	if len(plan.Services) != 2 {
		t.Fatalf("planned services = %+v, want the broker and observation service", plan.Services)
	}
	broker, observer := plan.Services[0], plan.Services[1]
	if broker.Name != "GoScreenTimePolicy" || broker.Account != "LocalSystem" ||
		broker.Startup != "Automatic" || !broker.Restart ||
		!slices.Contains(broker.Arguments, "-launch-broker-config") ||
		!slices.Contains(broker.Arguments, "-launch-broker-journal") {
		t.Errorf("broker plan = %+v, want automatic start, recovery and broker arguments", broker)
	}
	if observer.Name != "GoScreenTime" || observer.Account != `NT AUTHORITY\LocalService` ||
		observer.Startup != "Automatic" || !observer.Restart || observer.ServiceSID != "unrestricted" ||
		!slices.Contains(observer.DependsOn, broker.Name) ||
		!slices.Contains(observer.Arguments, "-enable-launch-broker") {
		t.Errorf("observation service plan = %+v, want automatic start, recovery, service SID and broker dependency", observer)
	}
}
