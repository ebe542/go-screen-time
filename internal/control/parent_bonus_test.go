package control

import (
	"errors"
	"testing"
	"time"

	"github.com/ebe542/go-screen-time/internal/managedapps"
	"github.com/ebe542/go-screen-time/internal/policy"
)

func TestParentSessionGrantBonus(t *testing.T) {
	const parentSID = "S-1-5-21-100-200-300-1001"
	const childID = "S-1-5-21-100-200-300-1002"
	at := time.Date(2026, time.December, 6, 12, 0, 0, 0, time.UTC)
	profile := managedapps.ChildProfile{SID: childID, Apps: []managedapps.App{
		{ID: "game", Policy: &policy.AppAccessPolicy{}}, {ID: "writer"},
	}}
	for _, tt := range []struct {
		name    string
		child   string
		app     string
		minutes int64
		login   bool
		want    bool
	}{
		{name: "shared budget", child: childID, minutes: 5, login: true, want: true},
		{name: "timed app", child: childID, app: "game", minutes: 5, login: true, want: true},
		{name: "not logged in", child: childID, minutes: 5},
		{name: "unknown child", child: "unknown", minutes: 5, login: true},
		{name: "unknown app", child: childID, app: "unknown", minutes: 5, login: true},
		{name: "unrestricted app", child: childID, app: "writer", minutes: 5, login: true},
		{name: "zero minutes", child: childID, login: true},
		{name: "negative minutes", child: childID, minutes: -1, login: true},
		{name: "overflow", child: childID, minutes: (1<<63-1)/int64(time.Minute) + 1, login: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			reads, grants := 0, 0
			reports := NewParentUsageReports(time.UTC, nil, nil).
				WithChildProfiles(func(sid string) (managedapps.ChildProfile, bool) {
					reads++
					return profile, sid == profile.SID
				}).WithBonusGrants(func(child, app string, grantedAt time.Time, duration time.Duration) error {
				grants++
				if child != childID || app != tt.app || !grantedAt.Equal(at) || duration != 5*time.Minute {
					t.Errorf("unexpected bonus grant: %q/%q at %v for %v", child, app, grantedAt, duration)
				}
				return nil
			})
			login := NewParentLogin(NewParentAuthenticator([]string{parentSID}, func(string) bool { return true }))
			session := NewParentSessionWithReports(parentSID, login, reports)
			if tt.login && !session.Login("test password", at) {
				t.Fatal("parent could not log in")
			}
			err := session.GrantBonus(ParentBonusGrant{ChildID: tt.child, AppID: tt.app, Minutes: tt.minutes}, at)
			if tt.want {
				if err != nil || grants != 1 {
					t.Errorf("grant returned %v with %d writes, want success and one write", err, grants)
				}
			} else if err == nil || grants != 0 {
				t.Errorf("grant returned %v with %d writes, want rejection without a write", err, grants)
			}
			if !tt.login && (!errors.Is(err, ErrParentLoginRequired) || reads != 0) {
				t.Errorf("unauthenticated grant returned %v with %d profile reads", err, reads)
			}
		})
	}
}
