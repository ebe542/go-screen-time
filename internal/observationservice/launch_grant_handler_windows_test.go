package observationservice

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestLaunchPolicyGrantHandlerConfirmsOnlySavedImports(t *testing.T) {
	ctx := context.Background()
	const child = "S-1-5-21-100-200-300-1001"
	path := filepath.Join(t.TempDir(), "launch-policy.json")
	backend := &testLaunchPolicyBackend{local: stateTestEmptyPolicy, effective: stateTestEmptyPolicy}
	invalidGrants := errors.New("unknown app ID")
	build := func(grants map[string][]string, _ map[string]string) ([]byte, error) {
		apps := grants[child]
		if len(apps) != 1 || apps[0] != "writer" {
			return nil, invalidGrants
		}
		return []byte(stateTestCandidate), nil
	}

	handle, err := newLaunchPolicyGrantHandler(ctx, backend, path, build)
	if err != nil {
		t.Fatal(err)
	}
	if err := handle(ctx, map[string][]string{child: {"unknown"}}, nil); !errors.Is(err, invalidGrants) {
		t.Fatalf("invalid request error = %v, want %v", err, invalidGrants)
	}
	if len(backend.writes) != 0 {
		t.Fatalf("invalid request wrote Windows policy: %q", backend.writes)
	}
	if got, err := loadLaunchPolicyJournal(path); err != nil || got != (launchPolicyRecord{Confirmed: stateTestEmptyPolicy}) {
		t.Fatalf("journal after invalid request = (%+v, %v), want initial confirmed state", got, err)
	}

	if err := handle(ctx, map[string][]string{child: {"writer"}}, nil); err != nil {
		t.Fatalf("apply valid grants: %v", err)
	}
	if backend.effective != stateTestCandidate || len(backend.writes) != 1 {
		t.Fatalf("effective policy = %q, writes = %q, want the verified candidate", backend.effective, backend.writes)
	}
	if got, err := loadLaunchPolicyJournal(path); err != nil || got != (launchPolicyRecord{Confirmed: stateTestCandidate}) {
		t.Fatalf("journal after success = (%+v, %v), want confirmed candidate with no pending policy", got, err)
	}
	if _, err := newLaunchPolicyGrantHandler(ctx, backend, path, build); err != nil {
		t.Fatalf("reopen broker with confirmed policy: %v", err)
	}
	if len(backend.writes) != 1 {
		t.Fatalf("restarting the broker wrote Windows policy: %q", backend.writes)
	}
}

func TestLaunchPolicyGrantHandlerRejectsInvalidStartupState(t *testing.T) {
	for _, tt := range []struct {
		name             string
		local, effective string
		journal          string
	}{
		{name: "corrupt journal", local: stateTestEmptyPolicy, effective: stateTestEmptyPolicy, journal: "{"},
		{name: "foreign effective policy without journal", local: stateTestEmptyPolicy, effective: stateTestForeignPolicy},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "launch-policy.json")
			if tt.journal != "" {
				if err := os.WriteFile(path, []byte(tt.journal), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			backend := &testLaunchPolicyBackend{local: tt.local, effective: tt.effective}
			handle, err := newLaunchPolicyGrantHandler(context.Background(), backend, path, func(map[string][]string, map[string]string) ([]byte, error) {
				t.Error("startup called the grant builder")
				return nil, errors.New("unexpected candidate build")
			})
			if handle != nil || err == nil || len(backend.writes) != 0 {
				t.Fatalf("handler available = %t, error = %v, writes = %q, want startup rejected", handle != nil, err, backend.writes)
			}
		})
	}
}
