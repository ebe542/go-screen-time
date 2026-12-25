package projecttool

import (
	"context"
	"debug/pe"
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

func TestWindowsInstallBuildUsesGUIOnlyForSessionHelper(t *testing.T) {
	script, err := filepath.Abs(filepath.Join("..", "..", "build-install.ps1"))
	if err != nil {
		t.Fatal(err)
	}
	outputDir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "powershell.exe",
		"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", script,
		"-OutputDirectory", outputDir)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build Windows install binaries: %v\n%s", err, output)
	}

	for _, tt := range []struct {
		name      string
		subsystem uint16
	}{
		{name: "sessionhelper.exe", subsystem: pe.IMAGE_SUBSYSTEM_WINDOWS_GUI},
		{name: "screentimed.exe", subsystem: pe.IMAGE_SUBSYSTEM_WINDOWS_CUI},
		{name: "screentime-parent.exe", subsystem: pe.IMAGE_SUBSYSTEM_WINDOWS_CUI},
	} {
		t.Run(tt.name, func(t *testing.T) {
			binary, err := pe.Open(filepath.Join(outputDir, tt.name))
			if err != nil {
				t.Fatal(err)
			}
			defer binary.Close()
			var subsystem uint16
			switch header := binary.OptionalHeader.(type) {
			case *pe.OptionalHeader32:
				subsystem = header.Subsystem
			case *pe.OptionalHeader64:
				subsystem = header.Subsystem
			default:
				t.Fatalf("unexpected PE optional header %T", header)
			}
			if subsystem != tt.subsystem {
				t.Fatalf("PE subsystem = %d, want %d", subsystem, tt.subsystem)
			}
		})
	}
}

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

func TestWindowsInstallerRegistersAndRollsBackHelperTasks(t *testing.T) {
	script, err := filepath.Abs(filepath.Join("..", "..", "install.ps1"))
	if err != nil {
		t.Fatal(err)
	}
	harness := filepath.Join(t.TempDir(), "test-helper-task-registration.ps1")
	const body = `param([string]$Installer)
$ErrorActionPreference = 'Stop'
$tokens = $null
$parseErrors = $null
$ast = [System.Management.Automation.Language.Parser]::ParseFile($Installer, [ref]$tokens, [ref]$parseErrors)
if ($parseErrors.Count -ne 0) { throw ($parseErrors -join '; ') }
$registration = $ast.Find({
    param($node)
    $node -is [System.Management.Automation.Language.FunctionDefinitionAst] -and
        $node.Name -eq 'Register-HelperTasks'
}, $true)
if ($null -eq $registration) { throw 'Register-HelperTasks is missing.' }
. ([scriptblock]::Create($registration.Extent.Text))

function New-ScheduledTaskAction {
    param($Execute, $Argument)
    @{ Execute = $Execute; Argument = $Argument }
}
function New-ScheduledTaskTrigger {
    param([switch]$AtLogOn, $User)
    @{ AtLogOn = [bool]$AtLogOn; User = $User }
}
function New-ScheduledTaskPrincipal {
    param($UserId, $LogonType, $RunLevel)
    @{ UserId = $UserId; LogonType = $LogonType; RunLevel = $RunLevel }
}
function New-ScheduledTaskSettingsSet {
    param($MultipleInstances, $ExecutionTimeLimit, [switch]$AllowStartIfOnBatteries, [switch]$DontStopIfGoingOnBatteries)
    if ($MultipleInstances -ne 'IgnoreNew' -or
        $ExecutionTimeLimit -isnot [TimeSpan] -or $ExecutionTimeLimit -ne [TimeSpan]::Zero -or
        -not $AllowStartIfOnBatteries -or -not $DontStopIfGoingOnBatteries) {
        throw 'Unexpected helper task settings.'
    }
    @{}
}
function Register-ScheduledTask {
    [CmdletBinding()]
    param($TaskName, $Action, $Trigger, $Principal, $Settings, [switch]$Force)
    $expected = $script:tasks[$script:registered.Count]
    if ($Force -or $TaskName -ne $expected.name -or
        $Action.Execute -ne $expected.executable -or
        $Action.Argument -ne '-pipe \\.\pipe\go-screen-time-observations -headless' -or
        -not $Trigger.AtLogOn -or $Trigger.User -ne $expected.child_sid -or
        $Principal.UserId -ne $expected.child_sid -or
        $Principal.LogonType -ne 'Interactive' -or $Principal.RunLevel -ne 'Limited' -or
        $null -eq $Settings) {
        throw "Unexpected registration parameters for $TaskName."
    }
    if ($script:failSecond -and $script:registered.Count -eq 1) {
        throw 'Simulated second registration failure.'
    }
    $script:registered.Add($TaskName)
}
function Unregister-ScheduledTask {
    [CmdletBinding()]
    param($TaskName, [switch]$Confirm)
    if ($Confirm) { throw 'Rollback must not prompt.' }
    $script:removed.Add($TaskName)
}

$script:tasks = @(foreach ($sid in @('S-1-5-21-100-200-300-1001', 'S-1-5-21-100-200-300-1002')) {
    [ordered]@{
        name = "GoScreenTime-SessionHelper-$sid"
        child_sid = $sid
        trigger = 'AtLogOn'
        logon_type = 'Interactive'
        run_level = 'Limited'
        executable = 'C:\Program Files\GoScreenTime\sessionhelper.exe'
        arguments = @('-pipe', '\\.\pipe\go-screen-time-observations', '-headless')
    }
})
$script:registered = [System.Collections.Generic.List[string]]::new()
$script:removed = [System.Collections.Generic.List[string]]::new()
$script:failSecond = $false
Register-HelperTasks -Tasks $script:tasks
if ($script:registered.Count -ne 2 -or $script:removed.Count -ne 0) {
    throw 'Successful registration did not leave both tasks in place.'
}

$script:registered.Clear()
$script:failSecond = $true
$failure = $null
try {
    Register-HelperTasks -Tasks $script:tasks
} catch {
    $failure = $_
}
if ($null -eq $failure -or $failure.Exception.Message -notmatch 'Simulated second registration failure') {
    throw "Expected the original registration error, got: $failure"
}
if ($script:registered.Count -ne 1 -or $script:removed.Count -ne 1 -or
    $script:removed[0] -ne $script:tasks[0].name) {
    throw 'Rollback must remove only the first, successfully registered task.'
}
`
	if err := os.WriteFile(harness, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "powershell.exe",
		"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", harness, script)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("exercise helper task registration: %v\n%s", err, output)
	}
}

func TestWindowsInstallerPlansOneHelperTaskPerChild(t *testing.T) {
	script, err := filepath.Abs(filepath.Join("..", "..", "install.ps1"))
	if err != nil {
		t.Fatal(err)
	}
	source := t.TempDir()
	const first = "S-1-5-21-100-200-300-1001"
	const second = "S-1-5-21-100-200-300-1002"
	profiles := `{"children":[{"sid":"` + first + `","apps":[]},{"sid":"` + second + `","apps":[]}],
		"parents":{"allowed_sids":["S-1-5-21-100-200-300-1003"]}}`
	if err := os.WriteFile(filepath.Join(source, "profiles.json"), []byte(profiles), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "powershell.exe",
		"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", script,
		"-Plan", "-SourceDirectory", source)
	data, err := cmd.Output()
	if err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			t.Fatalf("read install plan: %v\n%s", err, exit.Stderr)
		}
		t.Fatal(err)
	}

	var plan struct {
		HelperTasks []struct {
			Name       string   `json:"name"`
			ChildSID   string   `json:"child_sid"`
			Trigger    string   `json:"trigger"`
			LogonType  string   `json:"logon_type"`
			RunLevel   string   `json:"run_level"`
			Executable string   `json:"executable"`
			Arguments  []string `json:"arguments"`
		} `json:"helper_tasks"`
	}
	if err := json.Unmarshal(data, &plan); err != nil {
		t.Fatalf("decode install plan: %v\n%s", err, data)
	}
	if len(plan.HelperTasks) != 2 {
		t.Fatalf("helper tasks = %+v, want one task per child", plan.HelperTasks)
	}
	helper := filepath.Join(os.Getenv("ProgramFiles"), "GoScreenTime", "sessionhelper.exe")
	args := []string{"-pipe", `\\.\pipe\go-screen-time-observations`, "-headless"}
	for i, sid := range []string{first, second} {
		task := plan.HelperTasks[i]
		if task.Name != "GoScreenTime-SessionHelper-"+sid || task.ChildSID != sid ||
			task.Trigger != "AtLogOn" || task.LogonType != "Interactive" || task.RunLevel != "Limited" ||
			!strings.EqualFold(task.Executable, helper) || !slices.Equal(task.Arguments, args) {
			t.Errorf("helper task = %+v, want a limited interactive logon task for %s", task, sid)
		}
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
	rulesPath := filepath.Join(os.Getenv("ProgramData"), "GoScreenTime", "rules.db")
	rulesFlag := slices.Index(broker.Arguments, "-launch-broker-rules-db")
	if broker.Name != "GoScreenTimePolicy" || broker.Account != "LocalSystem" ||
		broker.Startup != "Automatic" || !broker.Restart ||
		rulesFlag < 0 || rulesFlag+1 >= len(broker.Arguments) ||
		broker.Arguments[rulesFlag+1] != rulesPath ||
		slices.Contains(broker.Arguments, "-launch-broker-config") ||
		!slices.Contains(broker.Arguments, "-launch-broker-journal") {
		t.Errorf("broker plan = %+v, want automatic start, recovery and broker arguments", broker)
	}
	if observer.Name != "GoScreenTime" || observer.Account != `NT AUTHORITY\LocalService` ||
		observer.Startup != "Automatic" || !observer.Restart || observer.ServiceSID != "unrestricted" ||
		!slices.Contains(observer.DependsOn, broker.Name) ||
		!slices.Contains(observer.Arguments, "-enable-launch-broker") ||
		!slices.Contains(observer.Arguments, "-use-broker-rules") ||
		slices.Contains(observer.Arguments, "-config") {
		t.Errorf("observation service plan = %+v, want automatic start, recovery, service SID and broker dependency", observer)
	}
}

func TestWindowsInstallerInitializesRulesBeforeRegisteringServices(t *testing.T) {
	script, err := filepath.Abs(filepath.Join("..", "..", "install.ps1"))
	if err != nil {
		t.Fatal(err)
	}
	const check = `
$ErrorActionPreference = 'Stop'
$tokens = $null
$parseErrors = $null
$ast = [System.Management.Automation.Language.Parser]::ParseFile($env:GST_INSTALLER, [ref]$tokens, [ref]$parseErrors)
if ($parseErrors.Count -gt 0) { throw $parseErrors[0] }
$initialize = @($ast.EndBlock.Statements | Where-Object {
    $_.Extent.Text -match '(?s)^Invoke-SetupTool\s+.*initialize-rules'
})
$register = $ast.Find({
    param($node)
    $node -is [System.Management.Automation.Language.CommandAst] -and $node.GetCommandName() -eq 'New-Service'
}, $true)
if ($initialize.Count -ne 1 -or $null -eq $register -or
    $initialize[0].Extent.StartOffset -ge $register.Extent.StartOffset) {
    throw 'Expected a checked initialize-rules command before service registration.'
}
$setupTool = $ast.Find({
    param($node)
    $node -is [System.Management.Automation.Language.FunctionDefinitionAst] -and $node.Name -eq 'Invoke-SetupTool'
}, $true)
. ([scriptblock]::Create($setupTool.Extent.Text))
try {
    Invoke-SetupTool $env:ComSpec @('/d', '/c', 'exit 17')
} catch {
    if ($_.Exception.Message -like '*failed with exit code 17*') { exit 0 }
    throw
}
throw 'Expected initialization failure to stop installation.'
`
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", check)
	cmd.Env = append(cmd.Environ(), "GST_INSTALLER="+script)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("check installer initialization order: %v\n%s", err, output)
	}
}
