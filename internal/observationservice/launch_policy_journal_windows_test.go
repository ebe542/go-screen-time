package observationservice

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestLoadLaunchPolicyJournal(t *testing.T) {
	for _, tt := range []struct {
		name string
		data string
	}{
		{name: "missing journal"},
		{name: "empty file", data: " "},
		{name: "invalid JSON", data: "{"},
		{name: "missing confirmed policy", data: "{}"},
		{name: "invalid confirmed policy", data: `{"confirmed":"not XML"}`},
		{name: "invalid pending policy", data: `{"confirmed":"<AppLockerPolicy/>","pending":"not XML"}`},
		{name: "trailing JSON", data: `{"confirmed":"<AppLockerPolicy/>"} {}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "launch-policy.json")
			if tt.data != "" {
				if err := os.WriteFile(path, []byte(tt.data), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			record, err := loadLaunchPolicyJournal(path)
			if record != (launchPolicyRecord{}) || (err != nil) != (tt.data != "") {
				t.Fatalf("load = (%+v, %v), want an empty record and error = %t", record, err, tt.data != "")
			}
		})
	}
}

func TestLaunchPolicyJournalReopensSavedState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "launch-policy.json")
	for _, want := range []launchPolicyRecord{
		{Confirmed: stateTestEmptyPolicy, Pending: stateTestCandidate},
		{Confirmed: stateTestCandidate},
	} {
		if err := saveLaunchPolicyJournal(path, want); err != nil {
			t.Fatal(err)
		}
		got, err := loadLaunchPolicyJournal(path)
		if err != nil || got != want {
			t.Fatalf("reopened journal = (%+v, %v), want %+v", got, err, want)
		}
	}
}

func TestLaunchPolicyJournalPreservesPreviousRecordOnReplaceFailure(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "launch-policy.json")
	previous := launchPolicyRecord{Confirmed: stateTestEmptyPolicy}
	pending := launchPolicyRecord{Confirmed: stateTestEmptyPolicy, Pending: stateTestCandidate}
	if err := saveLaunchPolicyJournal(path, previous); err != nil {
		t.Fatal(err)
	}

	replaceErr := errors.New("test file replacement failed")
	called := false
	err := saveLaunchPolicyJournalWithReplace(path, pending, func(source, destination string) error {
		called = true
		if filepath.Dir(source) != dir || source == path || destination != path {
			t.Errorf("replace paths = (%q, %q), want a temporary sibling and the journal", source, destination)
		}
		if got, err := loadLaunchPolicyJournal(source); err != nil || got != pending {
			t.Errorf("temporary journal = (%+v, %v), want %+v", got, err, pending)
		}
		return replaceErr
	})
	if !called || !errors.Is(err, replaceErr) {
		t.Fatalf("replace called = %t, save error = %v, want the replacement error", called, err)
	}
	if got, err := loadLaunchPolicyJournal(path); err != nil || got != previous {
		t.Errorf("journal after failure = (%+v, %v), want %+v", got, err, previous)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != filepath.Base(path) {
		t.Errorf("journal directory contains %v, want only the previous journal", entries)
	}
}
