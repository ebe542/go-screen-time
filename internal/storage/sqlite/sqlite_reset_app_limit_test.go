package sqlite

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/ebe542/go-screen-time/internal/policy"
)

func TestSQLiteDeleteAppLimitOverrideLeavesOtherRows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.db")
	ledger := mustOpenSQLiteLedger(t, path, time.UTC)
	t.Cleanup(func() { _ = ledger.Close() })
	keep := policy.AppLimitOverride{ChildID: "child-b", AppID: "game", Limit: 20 * time.Minute}
	for _, entry := range []policy.AppLimitOverride{
		{ChildID: "child-a", AppID: "game", Limit: 0}, keep,
	} {
		if err := ledger.SaveAppLimitOverride(entry.ChildID, entry.AppID, entry.Limit); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := ledger.DeleteAppLimitOverride("child-a", "game"); err != nil {
			t.Fatalf("delete override: %v", err)
		}
	}
	if err := ledger.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := mustOpenSQLiteLedger(t, path, time.UTC)
	t.Cleanup(func() { _ = reopened.Close() })
	if got, err := reopened.AppLimitOverrides(); err != nil || !slices.Equal(got, []policy.AppLimitOverride{keep}) {
		t.Errorf("overrides after reopening = %+v, %v, want only %+v", got, err, keep)
	}
}
