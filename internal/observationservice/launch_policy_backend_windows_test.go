package observationservice

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestWindowsLaunchPolicyImportSmoke(t *testing.T) {
	baselinePath := os.Getenv("GO_SCREEN_TIME_APPLOCKER_VM_SMOKE")
	if baselinePath == "" {
		t.Skip("set GO_SCREEN_TIME_APPLOCKER_VM_SMOKE to the verified baseline XML inside the test VM")
	}
	phase := os.Getenv("GO_SCREEN_TIME_APPLOCKER_VM_SMOKE_PHASE")
	switch phase {
	case "", "grant", "revoke":
	default:
		t.Fatalf("unexpected VM smoke phase %q, want grant, revoke or unset", phase)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	backend := newWindowsLaunchPolicyBackend(t.TempDir(), nil)
	guest, err := backend.runPowerShell(ctx, `$computer = Get-CimInstance Win32_ComputerSystem -ErrorAction Stop; `+
		`$computer.Manufacturer -eq 'Microsoft Corporation' -and $computer.Model -eq 'Virtual Machine'`, nil)
	if err != nil {
		t.Fatalf("identify Hyper-V guest: %v", err)
	}
	if string(guest) != "True" {
		t.Fatal("this smoke test requires a Hyper-V guest")
	}

	baseline, err := os.ReadFile(baselinePath)
	if err != nil {
		t.Fatalf("read baseline XML: %v", err)
	}
	var policy struct {
		XMLName     xml.Name `xml:"AppLockerPolicy"`
		Collections []struct {
			Type string `xml:"Type,attr"`
			Mode string `xml:"EnforcementMode,attr"`
		} `xml:"RuleCollection"`
	}
	if err := xml.Unmarshal(baseline, &policy); err != nil {
		t.Fatalf("decode baseline XML: %v", err)
	}
	modes := make(map[string]string, len(policy.Collections))
	for _, collection := range policy.Collections {
		modes[collection.Type] = collection.Mode
	}
	if len(policy.Collections) != 2 || modes["Exe"] != "Enabled" || modes["Appx"] != "AuditOnly" {
		t.Fatal("expected the tested baseline with Exe Enabled and Appx AuditOnly")
	}
	const path = `C:\Windows\System32\winver.exe`
	closeExceptions := []byte("</Exceptions>")
	if bytes.Count(baseline, closeExceptions) != 1 || strings.Contains(strings.ToLower(string(baseline)), "winver.exe") {
		t.Fatal("expected the tested single-child baseline without a winver exception")
	}
	withWinver := bytes.Replace(baseline, closeExceptions,
		[]byte(`<FilePathCondition Path="`+path+`"/></Exceptions>`), 1)
	if phase == "revoke" {
		if err := installLaunchPolicy(ctx, backend, withWinver, baseline); err != nil {
			t.Fatalf("revoke winver exception and verify baseline: %v", err)
		}
		t.Log("verified baseline VM policy without the winver exception")
		return
	}
	if err := installLaunchPolicy(ctx, backend, baseline, withWinver); err != nil {
		t.Fatalf("import and verify winver exception: %v", err)
	}
	if phase == "grant" {
		t.Log("verified winver exception in the effective VM policy; run the revoke phase after the interactive check")
		return
	}
	t.Cleanup(func() {
		restoreCtx, done := context.WithTimeout(context.Background(), 2*time.Minute)
		defer done()
		if err := installLaunchPolicy(restoreCtx, backend, withWinver, baseline); err != nil {
			t.Errorf("restore and verify baseline policy: %v", err)
		}
	})
	t.Log("verified winver exception in the effective VM policy")
}

func TestWindowsLaunchPolicyBackendUsesPowerShellAndCleansUpXML(t *testing.T) {
	ctx := context.Background()
	const policy = `<AppLockerPolicy Version="1"><!-- München --><RuleCollection Type="Appx" EnforcementMode="AuditOnly"><FilePublisherRule Id="e795fe00-9507-4a14-8d61-ff42e4c10425" Name="Allow signed packages" Description="test rule" UserOrGroupSid="S-1-1-0" Action="Allow"><Conditions><FilePublisherCondition PublisherName="*" ProductName="*" BinaryName="*"><BinaryVersionRange LowSection="0.0.0.0" HighSection="*"/></FilePublisherCondition></Conditions></FilePublisherRule></RuleCollection></AppLockerPolicy>`
	const importVersionRange = `LowSection="0.0.0.0" HighSection="65535.65535.65535.65535"`
	const pathVariable = "GO_SCREEN_TIME_LAUNCH_POLICY_PATH="
	var calls []string
	var importedPath string
	var importErr error
	backend := newWindowsLaunchPolicyBackend(t.TempDir(),
		func(_ context.Context, executable string, args, env []string) ([]byte, error) {
			switch strings.ToLower(filepath.Base(executable)) {
			case "powershell.exe":
				if !slices.Contains(args, "-NoProfile") || !slices.Contains(args, "-NonInteractive") {
					t.Errorf("unexpected PowerShell arguments: %v", args)
				}
				command := strings.Join(args, " ")
				switch {
				case strings.Contains(command, "Get-AppLockerPolicy -Local -Xml"):
					calls = append(calls, "local")
					return []byte(policy), nil
				case strings.Contains(command, "Get-AppLockerPolicy -Effective -Xml"):
					calls = append(calls, "effective")
					return []byte(policy), nil
				case strings.Contains(command, "Set-AppLockerPolicy -XmlPolicy $env:GO_SCREEN_TIME_LAUNCH_POLICY_PATH"):
					calls = append(calls, "import")
					importedPath = ""
					for _, entry := range env {
						if value, ok := strings.CutPrefix(entry, pathVariable); ok {
							importedPath = value
						}
					}
					data, err := os.ReadFile(importedPath)
					if err != nil {
						t.Fatalf("read temporary policy: %v", err)
					}
					if !bytes.Contains(data, []byte(importVersionRange)) ||
						!bytes.Contains(data, []byte(`PublisherName="*" ProductName="*" BinaryName="*"`)) ||
						strings.Contains(command, importedPath) {
						t.Errorf("temporary XML or command = (%q, %q), want numeric maximum, unchanged publisher wildcards and a separate path variable", data, command)
					}
					return nil, importErr
				default:
					t.Fatalf("unexpected PowerShell command: %s", command)
				}
			case "gpupdate.exe":
				calls = append(calls, "refresh")
				if !slices.Equal(args, []string{"/target:computer", "/force", "/wait:30"}) {
					t.Errorf("unexpected gpupdate arguments: %v", args)
				}
				return nil, nil
			default:
				t.Fatalf("unexpected executable: %s", executable)
			}
			return nil, nil
		})

	for _, read := range []func(context.Context) ([]byte, error){backend.ReadLocal, backend.ReadEffective} {
		got, err := read(ctx)
		if err != nil || string(got) != policy {
			t.Fatalf("read policy = (%q, %v), want original XML", got, err)
		}
	}
	for _, failure := range []error{nil, errors.New("test PowerShell failure")} {
		importErr = failure
		if err := backend.WriteLocal(ctx, []byte(policy)); !errors.Is(err, failure) {
			t.Errorf("write policy error = %v, want %v", err, failure)
		}
		if _, err := os.Stat(importedPath); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("stat temporary policy after import = %v, want file removed", err)
		}
	}
	if err := backend.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	wantCalls := []string{"local", "effective", "import", "import", "refresh"}
	if !slices.Equal(calls, wantCalls) {
		t.Errorf("commands = %v, want %v", calls, wantCalls)
	}
}
