package managedapps

import (
	"errors"
	"testing"
	"time"

	"github.com/ebe542/go-screen-time/internal/policy"
)

func TestRegistryEvaluateWebsiteAccess(t *testing.T) {
	const firefox = `C:\Program Files\Mozilla Firefox\firefox.exe`
	const otherBrowser = `C:\Browsers\other.exe`
	breakRule := policy.BreakRule{After: 45 * time.Minute, Duration: 10 * time.Minute}
	registry, err := NewRegistry([]ChildProfile{
		{
			SID:       childASID,
			BreakRule: breakRule,
			Apps: []App{
				{
					ID: "firefox", ExecutablePaths: []string{firefox},
					Websites: []Website{
						{ID: "school", Hostname: "schule.example"},
						{
							ID: "media", Hostname: "video.example",
							Policy: &policy.AppAccessPolicy{
								AppLimit: &policy.AppDailyLimit{Limit: 30 * time.Minute},
							},
						},
					},
				},
				{ID: "other", ExecutablePaths: []string{otherBrowser}},
			},
		},
		{
			SID:  childBSID,
			Apps: []App{{ID: "firefox", ExecutablePaths: []string{firefox}}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	at := time.Date(2027, time.January, 1, 15, 0, 0, 0, time.UTC)
	breakStartedAt := at.Add(-time.Minute)
	storeErr := errors.New("usage store unavailable")
	for _, tt := range []struct {
		name        string
		sid         string
		browser     string
		hostname    string
		storeAllows bool
		storeError  error
		want        AccessDecision
		wantCalls   int
	}{
		{"unlisted browser", childASID, `C:\Other\firefox.exe`, "schule.example", false, nil, AccessNotAllowlisted, 0},
		{"empty website list", childBSID, firefox, "schule.example", false, nil, AccessNotAllowlisted, 0},
		{"different browser", childASID, otherBrowser, "schule.example", false, nil, AccessNotAllowlisted, 0},
		{"unknown website", childASID, firefox, "unknown.example", true, nil, AccessNotAllowlisted, 0},
		{"subdomain needs its own rule", childASID, firefox, "portal.schule.example", false, nil, AccessNotAllowlisted, 0},
		{"lookalike hostname", childASID, firefox, "schule.example.invalid", false, nil, AccessNotAllowlisted, 0},
		{"unrestricted school site", childASID, firefox, "schule.example", false, nil, AccessAllowed, 0},
		{"case insensitive hostname", childASID, firefox, "SCHULE.Example", false, nil, AccessAllowed, 0},
		{"media time available", childASID, firefox, "video.example", true, nil, AccessAllowed, 1},
		{"media time exhausted", childASID, firefox, "video.example", false, nil, AccessBlocked, 1},
		{"storage failure", childASID, firefox, "video.example", false, storeErr, "", 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			store := accessStoreFunc(func(
				childID, appID string,
				gotAt time.Time,
				access policy.AppAccessPolicy,
				gotBreakStartedAt time.Time,
			) (bool, error) {
				calls++
				if childID != tt.sid || appID != "media" {
					t.Errorf("store received identifiers (%q, %q)", childID, appID)
				}
				if !gotAt.Equal(at) || !gotBreakStartedAt.Equal(breakStartedAt) {
					t.Errorf("store received times (%v, %v)", gotAt, gotBreakStartedAt)
				}
				if access.AppLimit == nil || access.AppLimit.Limit != 30*time.Minute {
					t.Errorf("store received unexpected limit: %+v", access.AppLimit)
				}
				if access.BreakRule != breakRule {
					t.Errorf("store received break rule %+v, want %+v", access.BreakRule, breakRule)
				}
				return tt.storeAllows, tt.storeError
			})

			got, err := registry.EvaluateWebsiteAccess(store, tt.sid, tt.browser, tt.hostname, at, breakStartedAt)
			if got != tt.want || !errors.Is(err, tt.storeError) {
				t.Errorf("website access = (%q, %v), want (%q, %v)", got, err, tt.want, tt.storeError)
			}
			if calls != tt.wantCalls {
				t.Errorf("store calls = %d, want %d", calls, tt.wantCalls)
			}
		})
	}
}

func TestNewRegistryValidatesWebsiteHostnames(t *testing.T) {
	for _, hostname := range []string{
		"", " ", " schule.example", "schule.example ", "https://schule.example",
		"schule.example/portal", "schule.example:443", "*.schule.example",
		"schule..example", "schule.example?test", "schule.example#login",
	} {
		t.Run(hostname, func(t *testing.T) {
			_, err := NewRegistry([]ChildProfile{{
				SID: childASID,
				Apps: []App{{
					ID: "browser", ExecutablePaths: []string{`C:\Browser\browser.exe`},
					Websites: []Website{{ID: "school", Hostname: hostname}},
				}},
			}})
			if err == nil {
				t.Errorf("accepted invalid hostname %q", hostname)
			}
		})
	}
}

func TestNewRegistryValidatesWebsiteAssignments(t *testing.T) {
	school := Website{ID: "school", Hostname: "schule.example"}
	for _, tt := range []struct {
		name        string
		first, next []Website
		wantError   bool
	}{
		{"empty website ID", []Website{{Hostname: "schule.example"}}, nil, true},
		{"duplicate hostname in one browser", []Website{school, {ID: "other", Hostname: "Schule.Example"}}, nil, true},
		{"duplicate ID in one browser", []Website{school, {ID: "school", Hostname: "video.example"}}, nil, true},
		{"duplicate ID across browsers", []Website{school}, []Website{{ID: "school", Hostname: "video.example"}}, true},
		{"ID matches earlier app", nil, []Website{{ID: "first", Hostname: "schule.example"}}, true},
		{"ID matches later app", []Website{{ID: "second", Hostname: "schule.example"}}, nil, true},
		{"same hostname across browsers", []Website{school}, []Website{{ID: "other", Hostname: "Schule.Example"}}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			apps := []App{
				{ID: "first", ExecutablePaths: []string{`C:\Browser\first.exe`}, Websites: tt.first},
				{ID: "second", ExecutablePaths: []string{`C:\Browser\second.exe`}, Websites: tt.next},
			}
			_, err := NewRegistry([]ChildProfile{
				{SID: childASID, Apps: apps},
				{SID: childBSID, Apps: apps},
			})
			if (err != nil) != tt.wantError {
				t.Errorf("NewRegistry error = %v, want error = %t", err, tt.wantError)
			}
		})
	}
}
