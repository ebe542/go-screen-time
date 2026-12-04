package sqlite

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/ebe542/go-screen-time/internal/policy"
)

func TestSQLiteAppLimitOverridesSurviveReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.db")
	ledger := mustOpenSQLiteLedger(t, path, time.UTC)
	t.Cleanup(func() { _ = ledger.Close() })
	if got, err := ledger.AppLimitOverrides(); err != nil || len(got) != 0 {
		t.Fatalf("initial overrides = %+v, error = %v, want none", got, err)
	}
	for _, entry := range []policy.AppLimitOverride{
		{ChildID: "child-a", AppID: "game", Limit: 30 * time.Minute},
		{ChildID: "child-a", AppID: "writer", Limit: 10 * time.Minute},
		{ChildID: "child-b", AppID: "game", Limit: 20 * time.Minute},
		{ChildID: "child-a", AppID: "game", Limit: 0},
	} {
		if err := ledger.SaveAppLimitOverride(entry.ChildID, entry.AppID, entry.Limit); err != nil {
			t.Fatalf("save app limit for %s/%s: %v", entry.ChildID, entry.AppID, err)
		}
	}
	if err := ledger.SaveAppLimitOverride("child-a", "game", -time.Minute); err == nil {
		t.Error("negative app limit was accepted")
	}
	if err := ledger.Close(); err != nil {
		t.Fatalf("close ledger: %v", err)
	}
	reopened := mustOpenSQLiteLedger(t, path, time.UTC)
	t.Cleanup(func() { _ = reopened.Close() })

	want := []policy.AppLimitOverride{
		{ChildID: "child-a", AppID: "game", Limit: 0},
		{ChildID: "child-a", AppID: "writer", Limit: 10 * time.Minute},
		{ChildID: "child-b", AppID: "game", Limit: 20 * time.Minute},
	}
	got, err := reopened.AppLimitOverrides()
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("reopened overrides = %+v, error = %v, want %+v", got, err, want)
	}
}
