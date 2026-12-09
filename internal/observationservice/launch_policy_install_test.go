package observationservice

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestLaunchPolicyKeyIgnoresEmptyPathRuleExceptions(t *testing.T) {
	const prefix = `<AppLockerPolicy Version="1"><RuleCollection Type="Exe" EnforcementMode="Enabled"><FilePathRule Id="e795fe00-9507-4a14-8d61-ff42e4c10425" Name="Allow executables" Description="test rule" UserOrGroupSid="S-1-1-0" Action="Allow"><Conditions><FilePathCondition Path="*"/></Conditions>`
	const suffix = `</FilePathRule></RuleCollection></AppLockerPolicy>`
	key, err := launchPolicyKey([]byte(prefix + `<Exceptions></Exceptions>` + suffix))
	if err != nil {
		t.Fatal(err)
	}
	if err := checkLaunchPolicy([]byte(prefix+suffix), key); err != nil {
		t.Errorf("missing and empty exceptions should match: %v", err)
	}
	if err := checkLaunchPolicy([]byte(prefix+`<Exceptions><FilePathCondition Path="C:\Windows\System32\winver.exe"/></Exceptions>`+suffix), key); err == nil {
		t.Error("an exception with a path matched an empty exceptions element")
	}
}

func TestLaunchPolicyKeyTreatsNumericMaximumAsUnbounded(t *testing.T) {
	const prefix = `<AppLockerPolicy Version="1"><RuleCollection Type="Appx" EnforcementMode="AuditOnly"><FilePublisherRule Id="e795fe00-9507-4a14-8d61-ff42e4c10425" Name="Allow signed packages" Description="test rule" UserOrGroupSid="S-1-1-0" Action="Allow"><Conditions><FilePublisherCondition PublisherName="*" ProductName="*" BinaryName="*"><BinaryVersionRange LowSection="0.0.0.0" HighSection="`
	const suffix = `"/></FilePublisherCondition></Conditions></FilePublisherRule></RuleCollection></AppLockerPolicy>`
	key, err := launchPolicyKey([]byte(prefix + "*" + suffix))
	if err != nil {
		t.Fatal(err)
	}
	if err := checkLaunchPolicy([]byte(prefix+"65535.65535.65535.65535"+suffix), key); err != nil {
		t.Errorf("numeric maximum should match the wildcard: %v", err)
	}
	if err := checkLaunchPolicy([]byte(prefix+"65535.65535.65535.65534"+suffix), key); err == nil {
		t.Error("a lower numeric bound matched the wildcard")
	}
}

func TestInstallLaunchPolicyVerifiesAndRestoresRules(t *testing.T) {
	const prior = `<AppLockerPolicy Version="1"><RuleCollection Type="Exe" EnforcementMode="AuditOnly"><FilePathRule Id="e795fe00-9507-4a14-8d61-ff42e4c10425" Name="Restrict child" Description="test rule" UserOrGroupSid="S-1-5-21-100-200-300-1001" Action="Deny"><Conditions><FilePathCondition Path="*"/></Conditions><Exceptions><FilePathCondition Path="%WINDIR%\explorer.exe"/></Exceptions></FilePathRule></RuleCollection></AppLockerPolicy>`
	desired := strings.Replace(prior, `</Exceptions>`, `<FilePathCondition Path="C:\Windows\System32\winver.exe"/></Exceptions>`, 1)
	foreign := strings.Replace(prior, `e795fe00-9507-4a14-8d61-ff42e4c10425`, `6f3a90c2-9fd8-4df8-aba3-ad91dd2e49d4`, 1)
	wrongMode := strings.Replace(desired, "AuditOnly", "Enabled", 1)
	reloadErr := errors.New("test refresh failed")
	for _, tt := range []struct {
		name             string
		local, effective string
		firstEffective   string
		firstRefreshErr  error
		wantError        bool
		wantWrites       []string
		wantRefreshes    int
		wantEffective    string
	}{
		{name: "verified import", local: prior, effective: prior, wantWrites: []string{desired}, wantRefreshes: 1, wantEffective: desired},
		{name: "foreign local rules", local: foreign, effective: prior, wantError: true, wantEffective: prior},
		{name: "foreign effective rules", local: prior, effective: foreign, wantError: true, wantEffective: foreign},
		{name: "same IDs but missing exception", local: prior, effective: prior, firstEffective: prior, wantError: true,
			wantWrites: []string{desired, prior}, wantRefreshes: 2, wantEffective: prior},
		{name: "same rules but wrong mode", local: prior, effective: prior, firstEffective: wrongMode, wantError: true,
			wantWrites: []string{desired, prior}, wantRefreshes: 2, wantEffective: prior},
		{name: "refresh failure", local: prior, effective: prior, firstRefreshErr: reloadErr, wantError: true,
			wantWrites: []string{desired, prior}, wantRefreshes: 2, wantEffective: prior},
	} {
		t.Run(tt.name, func(t *testing.T) {
			backend := &testLaunchPolicyBackend{
				local: tt.local, effective: tt.effective,
				firstEffective: tt.firstEffective, firstRefreshErr: tt.firstRefreshErr,
			}
			err := installLaunchPolicy(context.Background(), backend, []byte(prior), []byte(desired))
			if (err != nil) != tt.wantError {
				t.Errorf("install error = %v, want error %t", err, tt.wantError)
			}
			if tt.firstRefreshErr != nil && !errors.Is(err, tt.firstRefreshErr) {
				t.Errorf("install error = %v, want %v", err, tt.firstRefreshErr)
			}
			if !slices.Equal(backend.writes, tt.wantWrites) || backend.refreshes != tt.wantRefreshes {
				t.Errorf("writes = %v, refreshes = %d, want %v and %d", backend.writes, backend.refreshes, tt.wantWrites, tt.wantRefreshes)
			}
			if backend.effective != tt.wantEffective {
				t.Errorf("effective policy = %s, want %s", backend.effective, tt.wantEffective)
			}
		})
	}
}

type testLaunchPolicyBackend struct {
	local, effective string
	firstEffective   string
	firstRefreshErr  error
	writes           []string
	refreshes        int
}

func (b *testLaunchPolicyBackend) ReadLocal(context.Context) ([]byte, error) {
	return []byte(b.local), nil
}

func (b *testLaunchPolicyBackend) ReadEffective(context.Context) ([]byte, error) {
	return []byte(b.effective), nil
}

func (b *testLaunchPolicyBackend) WriteLocal(_ context.Context, data []byte) error {
	b.local = string(data)
	b.writes = append(b.writes, b.local)
	return nil
}

func (b *testLaunchPolicyBackend) Refresh(context.Context) error {
	b.refreshes++
	if b.refreshes == 1 {
		if b.firstRefreshErr != nil {
			return b.firstRefreshErr
		}
		if b.firstEffective != "" {
			b.effective = b.firstEffective
			return nil
		}
	}
	b.effective = b.local
	return nil
}
