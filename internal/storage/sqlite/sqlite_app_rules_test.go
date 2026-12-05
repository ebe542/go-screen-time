package sqlite

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/ebe542/go-screen-time/internal/policy"
)

func TestSQLiteAppRulesSurviveReopenAndRejectDuplicateIDs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.db")
	ledger := mustOpenSQLiteLedger(t, path, time.UTC)
	t.Cleanup(func() { _ = ledger.Close() })
	if got, err := ledger.AppRules(); err != nil || len(got) != 0 {
		t.Fatalf("initial app rules = %+v, error = %v, want none", got, err)
	}
	first := policy.StoredAppRule{
		ChildID: "child-a", AppID: "game",
		Definition: `{"id":"game","executable_paths":["C:\\Games\\game.exe","C:\\Games\\launcher.exe"],"policy":{"weekday_windows":[{"start":"14:00","end":"24:00"}],"weekend_windows":[],"app_limit_minutes":15}}`,
	}
	second := policy.StoredAppRule{
		ChildID: "child-b", AppID: "game",
		Definition: `{"id":"game","executable_paths":["C:\\School\\writer.exe"]}`,
	}
	for _, entry := range []policy.StoredAppRule{second, first} {
		if err := ledger.InsertAppRule(entry); err != nil {
			t.Fatalf("insert %q/%q: %v", entry.ChildID, entry.AppID, err)
		}
	}
	duplicate := first
	duplicate.Definition = second.Definition
	if err := ledger.InsertAppRule(duplicate); err == nil {
		t.Error("duplicate app ID for the same child was accepted")
	}
	if err := ledger.Close(); err != nil {
		t.Fatal(err)
	}

	reopened := mustOpenSQLiteLedger(t, path, time.UTC)
	t.Cleanup(func() { _ = reopened.Close() })
	want := []policy.StoredAppRule{first, second}
	if got, err := reopened.AppRules(); err != nil || !slices.Equal(got, want) {
		t.Errorf("app rules after reopening = %+v, error = %v, want %+v", got, err, want)
	}
}
