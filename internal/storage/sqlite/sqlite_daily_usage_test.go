package sqlite

import (
	"path/filepath"
	"slices"
	"testing"
	"time"
	_ "time/tzdata"

	"github.com/ebe542/go-screen-time/internal/usage"
)

func TestSQLiteWeeklyUsage(t *testing.T) {
	location, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	ledger := mustOpenSQLiteLedger(t, filepath.Join(t.TempDir(), "usage.db"), location)
	t.Cleanup(func() { _ = ledger.Close() })
	first := time.Date(2026, time.October, 25, 0, 0, 0, 0, location)
	access := sqliteTestAccessPolicy(t)
	for _, entry := range []struct {
		childID  string
		appID    string
		start    time.Time
		duration time.Duration
	}{
		{"child-a", "excluded", first.Add(-time.Hour), time.Minute},
		{"child-a", "writer", first.Add(time.Hour), 3 * time.Minute},
		{"child-a", "game", first.AddDate(0, 0, 2), 5 * time.Minute},
		{"child-b", "other", first.AddDate(0, 0, 1), time.Minute},
		{"child-a", "game", first.AddDate(0, 0, 6), 7 * time.Minute},
		{"child-a", "excluded", first.AddDate(0, 0, 7), time.Minute},
	} {
		if err := ledger.RecordAppUsageWithGrants(entry.childID, entry.appID,
			entry.start, entry.start.Add(entry.duration), access); err != nil {
			t.Fatalf("record usage for %s/%s: %v", entry.childID, entry.appID, err)
		}
	}

	got, err := ledger.WeeklyUsage("child-a", first.Add(12*time.Hour).UTC())
	if err != nil {
		t.Fatalf("read weekly usage: %v", err)
	}
	want := []struct {
		date   string
		actual time.Duration
		apps   []usage.AppDailyUsage
	}{
		{date: "2026-10-25", actual: 3 * time.Minute, apps: []usage.AppDailyUsage{{AppID: "writer", Actual: 3 * time.Minute}}},
		{date: "2026-10-26"},
		{date: "2026-10-27", actual: 5 * time.Minute, apps: []usage.AppDailyUsage{{AppID: "game", Actual: 5 * time.Minute}}},
		{date: "2026-10-28"},
		{date: "2026-10-29"},
		{date: "2026-10-30"},
		{date: "2026-10-31", actual: 7 * time.Minute, apps: []usage.AppDailyUsage{{AppID: "game", Actual: 7 * time.Minute}}},
	}
	if len(got) != len(want) {
		t.Fatalf("weekly usage has %d days, want %d", len(got), len(want))
	}
	for i, expected := range want {
		day := got[i]
		if day.Date != expected.date || day.Actual != expected.actual || !slices.Equal(day.Apps, expected.apps) {
			t.Errorf("day %d = %+v, want %+v", i, day, expected)
		}
	}
}

func TestSQLiteDailyUsage(t *testing.T) {
	location := time.FixedZone("policy", 3600)
	ledger := mustOpenSQLiteLedger(t, filepath.Join(t.TempDir(), "usage.db"), location)
	t.Cleanup(func() { _ = ledger.Close() })
	at := time.Date(2026, time.November, 26, 23, 30, 0, 0, time.UTC)
	access := sqliteTestAccessPolicy(t)
	record := func(childID, appID string, start time.Time, duration time.Duration) {
		t.Helper()
		if err := ledger.RecordAppUsageWithGrants(childID, appID, start, start.Add(duration), access); err != nil {
			t.Fatalf("record usage for %s/%s: %v", childID, appID, err)
		}
	}
	record("child-a", "writer", at, 3*time.Minute)
	record("child-a", "game", at.Add(3*time.Minute), 2*time.Minute)
	record("child-a", "game", at.Add(5*time.Minute), time.Minute)
	record("child-b", "game", at, 7*time.Minute)
	record("child-a", "game", at.Add(-time.Hour), 11*time.Minute)

	for _, tt := range []struct {
		name    string
		childID string
		at      time.Time
		actual  time.Duration
		apps    []usage.AppDailyUsage
	}{
		{name: "first child", childID: "child-a", at: at.Add(time.Hour), actual: 6 * time.Minute, apps: []usage.AppDailyUsage{
			{AppID: "game", Actual: 3 * time.Minute},
			{AppID: "writer", Actual: 3 * time.Minute},
		}},
		{name: "second child", childID: "child-b", at: at, actual: 7 * time.Minute, apps: []usage.AppDailyUsage{
			{AppID: "game", Actual: 7 * time.Minute},
		}},
		{name: "previous local day in same UTC day", childID: "child-a", at: at.Add(-time.Hour), actual: 11 * time.Minute, apps: []usage.AppDailyUsage{
			{AppID: "game", Actual: 11 * time.Minute},
		}},
		{name: "empty day", childID: "child-a", at: at.Add(24 * time.Hour)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ledger.DailyUsage(tt.childID, tt.at)
			if err != nil {
				t.Fatalf("read daily usage: %v", err)
			}
			if got.Actual != tt.actual || !slices.Equal(got.Apps, tt.apps) {
				t.Errorf("daily usage = %+v, want total %s and apps %+v", got, tt.actual, tt.apps)
			}
		})
	}
}
