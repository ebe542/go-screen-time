package observationservice

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/ebe542/go-screen-time/internal/managedapps"
)

func TestApplyLaunchPolicyGrants(t *testing.T) {
	const child = "S-1-5-21-100-200-300-1001"
	const writer = `C:\School\writer.exe`
	const prior = `<AppLockerPolicy Version="1"/>`
	baseline := []string{`%WINDIR%\explorer.exe`}
	registry, err := managedapps.NewRegistry([]managedapps.ChildProfile{
		{SID: child, Apps: []managedapps.App{{ID: "writer", ExecutablePaths: []string{writer}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	grants := map[string][]string{child: {"writer"}}
	desired, err := managedapps.BuildGrantedLaunchPolicyXML(registry, baseline, grants)
	if err != nil {
		t.Fatal(err)
	}
	restoreErr := errors.New("test restoration refresh failed")

	for _, tt := range []struct {
		name        string
		grants      map[string][]string
		ignoreFirst bool
		restoreErr  error
		wantErr     string
		wantWrites  []string
	}{
		{name: "verified import", grants: grants, wantWrites: []string{string(desired)}},
		{name: "invalid grants", grants: map[string][]string{child: {"unknown"}}, wantErr: "unknown app ID"},
		{name: "verification failure", grants: grants, ignoreFirst: true,
			wantErr: "verify effective launch policy", wantWrites: []string{string(desired), prior}},
		{name: "restoration failure", grants: grants, ignoreFirst: true, restoreErr: restoreErr,
			wantErr: "restore previous launch policy", wantWrites: []string{string(desired), prior}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			backend := &grantRestoreTestBackend{
				testLaunchPolicyBackend: testLaunchPolicyBackend{local: prior, effective: prior},
				restoreErr:              tt.restoreErr,
			}
			if tt.ignoreFirst {
				backend.firstEffective = prior
			}

			confirmed, err := applyLaunchPolicyGrants(context.Background(), backend, []byte(prior), registry, baseline, tt.grants)
			if tt.wantErr == "" {
				if err != nil || string(confirmed) != string(desired) || backend.effective != string(confirmed) {
					t.Fatalf("confirmed = %q, effective = %q, error = %v, want the verified candidate", confirmed, backend.effective, err)
				}
			} else {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) || len(confirmed) != 0 {
					t.Fatalf("confirmed = %q, error = %v, want no confirmation and error containing %q", confirmed, err, tt.wantErr)
				}
				if tt.restoreErr == nil && (backend.local != prior || backend.effective != prior) {
					t.Errorf("local = %q, effective = %q, want previous policy", backend.local, backend.effective)
				}
				if tt.restoreErr != nil && (!errors.Is(err, tt.restoreErr) || !strings.Contains(err.Error(), "verify effective launch policy")) {
					t.Errorf("error = %v, want both verification and restoration failures", err)
				}
			}
			if !slices.Equal(backend.writes, tt.wantWrites) || backend.refreshes != len(tt.wantWrites) {
				t.Errorf("writes = %q, refreshes = %d, want writes %q and one refresh per write", backend.writes, backend.refreshes, tt.wantWrites)
			}
		})
	}
}

type grantRestoreTestBackend struct {
	testLaunchPolicyBackend
	restoreErr error
}

func (b *grantRestoreTestBackend) Refresh(ctx context.Context) error {
	if b.refreshes == 1 && b.restoreErr != nil {
		b.refreshes++
		return b.restoreErr
	}
	return b.testLaunchPolicyBackend.Refresh(ctx)
}
