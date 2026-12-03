package control

import (
	"errors"
	"testing"
	"time"

	"github.com/ebe542/go-screen-time/internal/usage"
)

func TestParentSessionWeeklyUsageUsesServiceCalendarDate(t *testing.T) {
	const parentSID = "S-1-5-21-100-200-300-1001"
	const childID = "S-1-5-21-100-200-300-1002"
	const date = "2026-12-03"
	location := time.FixedZone("policy", 3600)
	wantDay := time.Date(2026, time.December, 3, 0, 0, 0, 0, location)
	login := NewParentLogin(NewParentAuthenticator([]string{parentSID}, func(password string) bool {
		return password == "test parent password"
	}))
	reads := 0
	reports := NewParentUsageReports(location, nil, func(id string, from time.Time) ([]usage.DatedDailyUsage, error) {
		reads++
		if id != childID || !from.Equal(wantDay) || from.Location() != location {
			t.Errorf("weekly query = (%q, %v), want (%q, %v)", id, from, childID, wantDay)
		}
		return []usage.DatedDailyUsage{{Date: date, DailyUsage: usage.DailyUsage{Actual: time.Minute}}}, nil
	})
	session := NewParentSessionWithReports(parentSID, login, reports)
	if got, err := session.WeeklyUsage(childID, date); !errors.Is(err, ErrParentLoginRequired) || len(got) != 0 || reads != 0 {
		t.Fatalf("unauthenticated report = %+v, error = %v, reads = %d", got, err, reads)
	}
	if !session.Login("test parent password", wantDay) {
		t.Fatal("parent could not log in")
	}
	for _, invalid := range []string{"", "2026-02-30", "2026-12-03T00:00:00Z"} {
		if got, err := session.WeeklyUsage(childID, invalid); err == nil || len(got) != 0 || reads != 0 {
			t.Errorf("report for invalid date %q = %+v, error = %v, reads = %d", invalid, got, err, reads)
		}
	}
	got, err := session.WeeklyUsage(childID, date)
	if err != nil || len(got) != 1 || got[0].Date != date || got[0].Actual != time.Minute || reads != 1 {
		t.Fatalf("weekly report = %+v, error = %v, reads = %d", got, err, reads)
	}
}

func TestParentSessionRequiresLoginOnEachConnection(t *testing.T) {
	const parentSID = "S-1-5-21-100-200-300-1001"
	const childSID = "S-1-5-21-100-200-300-1002"
	const password = "test parent password"
	at := time.Unix(100, 0).UTC()
	login := NewParentLogin(NewParentAuthenticator([]string{parentSID}, func(candidate string) bool {
		return candidate == password
	}))
	reads := 0
	read := func(childID string, day time.Time) (usage.DailyUsage, error) {
		reads++
		if childID != "child-a" || day != at {
			t.Errorf("usage query = (%q, %v), want (%q, %v)", childID, day, "child-a", at)
		}
		return usage.DailyUsage{Actual: 3 * time.Minute}, nil
	}
	assertDenied := func(session *ParentSession) {
		t.Helper()
		before := reads
		if _, err := session.DailyUsage("child-a", at); err == nil || reads != before {
			t.Fatalf("unauthenticated query error = %v, store reads = %d, want error and %d reads", err, reads, before)
		}
	}

	parent := NewParentSession(parentSID, login, read)
	assertDenied(parent)
	if parent.Login("wrong", at) {
		t.Fatal("wrong password was accepted")
	}
	assertDenied(parent)
	if !parent.Login(password, at) {
		t.Fatal("parent could not log in")
	}
	got, err := parent.DailyUsage("child-a", at)
	if err != nil || got.Actual != 3*time.Minute || reads != 1 {
		t.Fatalf("daily usage = %+v, error = %v, store reads = %d, want 3m, nil and 1", got, err, reads)
	}

	assertDenied(NewParentSession(parentSID, login, read))
	child := NewParentSession(childSID, login, read)
	if child.Login(password, at) {
		t.Fatal("child with the correct password received parent access")
	}
	assertDenied(child)
}

func TestParentSessionSharesLockoutAcrossConnections(t *testing.T) {
	const sid = "S-1-5-21-100-200-300-1001"
	const password = "test parent password"
	at := time.Unix(100, 0).UTC()
	login := NewParentLogin(NewParentAuthenticator([]string{sid}, func(candidate string) bool {
		return candidate == password
	}))
	for i := range 5 {
		if NewParentSession(sid, login, nil).Login("wrong", at) {
			t.Fatalf("failed attempt %d was accepted", i+1)
		}
	}
	if NewParentSession(sid, login, nil).Login(password, at.Add(59*time.Second)) {
		t.Fatal("a new connection bypassed the account lockout")
	}
	if !NewParentSession(sid, login, nil).Login(password, at.Add(time.Minute)) {
		t.Fatal("account remained locked after the waiting period")
	}
}
