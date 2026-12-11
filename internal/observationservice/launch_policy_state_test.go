package observationservice

import (
	"context"
	"errors"
	"reflect"
	"testing"
)

const stateTestEmptyPolicy = `<AppLockerPolicy Version="1"/>`
const stateTestCandidate = `<AppLockerPolicy Version="1"><RuleCollection Type="Exe" EnforcementMode="AuditOnly"/></AppLockerPolicy>`
const stateTestForeignPolicy = `<AppLockerPolicy Version="1"><RuleCollection Type="Dll" EnforcementMode="Enabled"/></AppLockerPolicy>`

func TestNewLaunchPolicyStateChecksWindowsOnStartup(t *testing.T) {
	for _, tt := range []struct {
		name             string
		local, effective string
		record           launchPolicyRecord
		wantConfirmed    string
	}{
		{name: "first start with empty policy", local: stateTestEmptyPolicy, effective: stateTestEmptyPolicy, wantConfirmed: stateTestEmptyPolicy},
		{name: "first start with foreign local policy", local: stateTestForeignPolicy, effective: stateTestEmptyPolicy},
		{name: "first start with foreign effective policy", local: stateTestEmptyPolicy, effective: stateTestForeignPolicy},
		{name: "restart with confirmed policy", local: stateTestCandidate, effective: stateTestCandidate,
			record: launchPolicyRecord{Confirmed: stateTestCandidate}, wantConfirmed: stateTestCandidate},
		{name: "restart with foreign effective policy", local: stateTestCandidate, effective: stateTestForeignPolicy,
			record: launchPolicyRecord{Confirmed: stateTestCandidate}},
		{name: "restart after pending policy took effect", local: stateTestCandidate, effective: stateTestCandidate,
			record: launchPolicyRecord{Confirmed: stateTestEmptyPolicy, Pending: stateTestCandidate}, wantConfirmed: stateTestCandidate},
		{name: "restart before pending policy was applied", local: stateTestEmptyPolicy, effective: stateTestEmptyPolicy,
			record: launchPolicyRecord{Confirmed: stateTestEmptyPolicy, Pending: stateTestCandidate}, wantConfirmed: stateTestEmptyPolicy},
		{name: "restart with partially applied pending policy", local: stateTestCandidate, effective: stateTestEmptyPolicy,
			record: launchPolicyRecord{Confirmed: stateTestEmptyPolicy, Pending: stateTestCandidate}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			backend := &testLaunchPolicyBackend{local: tt.local, effective: tt.effective}
			var saved []launchPolicyRecord
			state, err := newLaunchPolicyState(context.Background(), backend, tt.record, func(record launchPolicyRecord) error {
				saved = append(saved, record)
				return nil
			})
			if len(backend.writes) != 0 {
				t.Fatalf("startup wrote Windows policy: %q", backend.writes)
			}
			if tt.wantConfirmed == "" {
				if err == nil || state != nil || len(saved) != 0 {
					t.Fatalf("state = %v, error = %v, saved = %+v, want startup rejected", state, err, saved)
				}
				return
			}
			if err != nil || state == nil {
				t.Fatalf("startup failed: %v", err)
			}
			if tt.record.Pending != "" || tt.record.Confirmed == "" {
				want := []launchPolicyRecord{{Confirmed: tt.wantConfirmed}}
				if !reflect.DeepEqual(saved, want) {
					t.Fatalf("saved = %+v, want %+v", saved, want)
				}
			} else if len(saved) != 0 {
				t.Fatalf("already confirmed state was written again: %+v", saved)
			}
		})
	}
}

func TestLaunchPolicyStateApply(t *testing.T) {
	saveErr := errors.New("test journal write failed")
	restoreErr := errors.New("test restoration failed")
	initial := launchPolicyRecord{Confirmed: stateTestEmptyPolicy}
	pending := launchPolicyRecord{Confirmed: stateTestEmptyPolicy, Pending: stateTestCandidate}
	confirmed := launchPolicyRecord{Confirmed: stateTestCandidate}

	for _, tt := range []struct {
		name        string
		refreshErr  error
		restoreErr  error
		failSave    int
		wantErr     error
		wantSaved   []launchPolicyRecord
		wantWrites  int
		wantBlocked bool
	}{
		{name: "save pending before import and confirm after", wantSaved: []launchPolicyRecord{pending, confirmed}, wantWrites: 1},
		{name: "failed pending write prevents import", failSave: 1, wantErr: saveErr, wantSaved: []launchPolicyRecord{pending}},
		{name: "failed confirmation stops further imports", failSave: 2, wantErr: saveErr,
			wantSaved: []launchPolicyRecord{pending, confirmed}, wantWrites: 1, wantBlocked: true},
		{name: "verified rollback clears pending", refreshErr: saveErr, wantErr: saveErr,
			wantSaved: []launchPolicyRecord{pending, initial}, wantWrites: 2},
		{name: "failed rollback leaves pending and stops imports", refreshErr: saveErr, restoreErr: restoreErr, wantErr: restoreErr,
			wantSaved: []launchPolicyRecord{pending}, wantWrites: 2, wantBlocked: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			backend := &grantRestoreTestBackend{
				testLaunchPolicyBackend: testLaunchPolicyBackend{
					local: stateTestEmptyPolicy, effective: stateTestEmptyPolicy, firstRefreshErr: tt.refreshErr,
				},
				restoreErr: tt.restoreErr,
			}
			var saved []launchPolicyRecord
			state, err := newLaunchPolicyState(ctx, backend, initial, func(record launchPolicyRecord) error {
				saved = append(saved, record)
				if record.Pending != "" && len(backend.writes) != 0 {
					t.Error("pending was written after the Windows import started")
				}
				if record == confirmed && backend.effective != stateTestCandidate {
					t.Error("confirmation was written before Windows reported the new effective policy")
				}
				if len(saved) == tt.failSave {
					return saveErr
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}

			err = state.apply(ctx, []byte(stateTestCandidate))
			if !errors.Is(err, tt.wantErr) {
				t.Errorf("apply error = %v, want %v", err, tt.wantErr)
			}
			if !reflect.DeepEqual(saved, tt.wantSaved) || len(backend.writes) != tt.wantWrites {
				t.Errorf("saved = %+v, writes = %d, want %+v and %d writes", saved, len(backend.writes), tt.wantSaved, tt.wantWrites)
			}
			if tt.wantBlocked {
				if err := state.apply(ctx, []byte(stateTestCandidate)); err == nil {
					t.Error("second import was accepted after state became uncertain")
				}
				if len(backend.writes) != tt.wantWrites || !reflect.DeepEqual(saved, tt.wantSaved) {
					t.Error("blocked import changed Windows policy or journal")
				}
			}
		})
	}
}
