package observationservice

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ebe542/go-screen-time/internal/control"
	"github.com/ebe542/go-screen-time/internal/policy"
)

func TestLoadServiceConfigParentAccess(t *testing.T) {
	const parentSID = "S-1-5-21-100-200-300-1002"
	const password = "test parent password"
	verifier, err := control.HashParentPassword(password)
	if err != nil {
		t.Fatalf("hash test password: %v", err)
	}
	for _, tt := range []struct {
		name    string
		parents map[string]any
		wantErr bool
	}{
		{name: "omitted"},
		{name: "configured", parents: map[string]any{"allowed_sids": []string{parentSID}, "password_verifier": verifier}},
		{name: "missing accounts", parents: map[string]any{"password_verifier": verifier}, wantErr: true},
		{name: "blank account", parents: map[string]any{"allowed_sids": []string{" "}, "password_verifier": verifier}, wantErr: true},
		{name: "missing verifier", parents: map[string]any{"allowed_sids": []string{parentSID}}, wantErr: true},
		{name: "invalid verifier", parents: map[string]any{"allowed_sids": []string{parentSID}, "password_verifier": "invalid"}, wantErr: true},
		{name: "child account is also a parent", parents: map[string]any{"allowed_sids": []string{configTestSID}, "password_verifier": verifier}, wantErr: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var document map[string]any
			if err := json.Unmarshal([]byte(validProfileJSON), &document); err != nil {
				t.Fatalf("decode test config: %v", err)
			}
			if tt.parents != nil {
				document["parents"] = tt.parents
			}
			encoded, err := json.Marshal(document)
			if err != nil {
				t.Fatalf("encode test config: %v", err)
			}

			registry, login, err := LoadServiceConfig(strings.NewReader(string(encoded)))
			if tt.wantErr {
				if err == nil {
					t.Fatal("accepted invalid parent settings")
				}
				return
			}
			if err != nil {
				t.Fatalf("load service config: %v", err)
			}
			if registry == nil {
				t.Fatal("service config did not return a child registry")
			}
			if _, ok := registry.Match(configTestSID, configTestWriter); !ok {
				t.Fatal("child allowlist was lost")
			}
			if tt.parents == nil {
				if login != nil {
					t.Fatal("parent login enabled without configuration")
				}
				return
			}
			at := time.Unix(100, 0).UTC()
			if login == nil || !login.Authenticate(parentSID, password, at) {
				t.Fatal("configured parent could not authenticate")
			}
			if login.Authenticate(configTestSID, password, at) {
				t.Fatal("child account obtained parent access")
			}
		})
	}
}

const (
	configTestSID    = "S-1-5-21-100-200-300-1001"
	configTestGame   = `C:\Games\Example\game.exe`
	configTestSecond = `C:\Games\Second\game.exe`
	configTestWriter = `C:\School\writer.exe`
)

const validProfileJSON = `{
  "children": [
    {
      "sid": "S-1-5-21-100-200-300-1001",
      "daily_budget": {"weekday_minutes": 120, "weekend_minutes": 180},
      "break": {"after_minutes": 45, "duration_minutes": 10},
      "apps": [
        {
          "id": "example-game",
          "executable_paths": ["C:\\Games\\Example\\game.exe"],
          "policy": {
            "weekday_windows": [{"start": "14:00", "end": "19:00"}],
            "weekend_windows": [{"start": "10:00", "end": "19:00"}]
          }
        },
        {
          "id": "second-game",
          "executable_paths": ["C:\\Games\\Second\\game.exe"],
          "policy": {"app_limit_minutes": 0}
        },
        {
          "id": "writer",
          "executable_paths": ["C:\\School\\writer.exe"]
        }
      ]
    }
  ]
}`

func TestLoadRuleInitializationConfigImportsWebsites(t *testing.T) {
	const profileJSON = `{
		"children": [{
			"sid": "S-1-5-21-100-200-300-1001",
			"daily_budget": {"weekday_minutes": 120, "weekend_minutes": 180},
			"break": {"after_minutes": 45, "duration_minutes": 10},
			"apps": [{
				"id": "firefox",
				"executable_paths": ["C:\\Firefox\\firefox.exe"],
				"websites": [
					{"id": "school", "hostname": "schule.example"},
					{"id": "media", "hostname": "video.example", "policy": {
						"weekday_windows": [{"start": "14:00", "end": "19:00"}],
						"weekend_windows": [{"start": "10:00", "end": "20:00"}],
						"app_limit_minutes": 30
					}}
				]
			}]
		}]
	}`
	registry, _, err := LoadRuleInitializationConfig(strings.NewReader(profileJSON), "profiles.json")
	if err != nil {
		t.Fatal(err)
	}
	profile, found := registry.Profile(configTestSID)
	if !found || len(profile.Apps) != 1 {
		t.Fatalf("profile = %+v, want one browser", profile)
	}
	browser := profile.Apps[0]
	if browser.ID != "firefox" || browser.Policy != nil || len(browser.Websites) != 2 {
		t.Fatalf("browser = %+v, want an unrestricted browser with two websites", browser)
	}
	school, media := browser.Websites[0], browser.Websites[1]
	if school.ID != "school" || school.Hostname != "schule.example" || school.Policy != nil {
		t.Errorf("school = %+v, want unrestricted access", school)
	}
	if media.ID != "media" || media.Hostname != "video.example" || media.Policy == nil {
		t.Fatalf("media = %+v, want a timed website", media)
	}
	access := media.Policy
	if access.AppLimit == nil || access.AppLimit.Limit != 30*time.Minute ||
		access.SharedBudget.WeekdayLimit != 120*time.Minute || access.SharedBudget.WeekendLimit != 180*time.Minute ||
		access.BreakRule != (policy.BreakRule{After: 45 * time.Minute, Duration: 10 * time.Minute}) ||
		len(access.Schedule.WeekdayWindows) != 1 || len(access.Schedule.WeekendWindows) != 1 {
		t.Errorf("website policy = %+v, want the configured limit, budget, break and windows", access)
	}
}

func TestLoadRuleInitializationConfigValidatesWebsites(t *testing.T) {
	const budget = `"daily_budget":{"weekday_minutes":120,"weekend_minutes":180},`
	const browser = `"id":"firefox","executable_paths":["C:\\Firefox\\firefox.exe"],`
	const school = `"websites":[{"id":"school","hostname":"schule.example"}]`
	const media = `"websites":[{"id":"media","hostname":"video.example","policy":{"app_limit_minutes":30}}]`
	for _, tt := range []struct {
		name    string
		child   string
		app     string
		wantErr bool
	}{
		{"unrestricted website without budget", "", school, false},
		{"timed browser with websites", budget, `"policy":{"app_limit_minutes":30},` + school, true},
		{"timed website without budget", "", media, true},
		{"invalid hostname", "", `"websites":[{"id":"school","hostname":"*.example"}]`, true},
		{"invalid time limit", budget, `"websites":[{"id":"media","hostname":"video.example","policy":{"app_limit_minutes":-1}}]`, true},
		{"unknown website field", "", `"websites":[{"id":"school","hostname":"schule.example","extra":true}]`, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			document := `{"children":[{"sid":"` + configTestSID + `",` + tt.child + `"apps":[{` + browser + tt.app + `}]}]}`
			_, _, err := LoadRuleInitializationConfig(strings.NewReader(document), "profiles.json")
			if (err != nil) != tt.wantErr {
				t.Errorf("load initial profiles: %v, want error = %t", err, tt.wantErr)
			}
		})
	}
}

func TestLoadRegistryAppliesChildAndAppRules(t *testing.T) {
	registry, err := LoadRegistry(strings.NewReader(validProfileJSON))
	if err != nil {
		t.Fatalf("load registry: %v", err)
	}

	wantBudget := policy.DailyBudget{
		WeekdayLimit: 2 * time.Hour,
		WeekendLimit: 3 * time.Hour,
	}
	wantBreak := policy.BreakRule{
		After:    45 * time.Minute,
		Duration: 10 * time.Minute,
	}

	game, ok := registry.Match(configTestSID, configTestGame)
	if !ok || game.Policy == nil {
		t.Fatal("time-limited game not found")
	}
	if game.Policy.AppLimit != nil {
		t.Error("omitted app limit did not remain optional")
	}

	second, ok := registry.Match(configTestSID, configTestSecond)
	if !ok || second.Policy == nil {
		t.Fatal("second time-limited game not found")
	}
	if second.Policy.AppLimit == nil || second.Policy.AppLimit.Limit != 0 {
		t.Error("explicit zero app limit was lost")
	}

	for _, access := range []*policy.AppAccessPolicy{game.Policy, second.Policy} {
		if access.SharedBudget != wantBudget || access.BreakRule != wantBreak {
			t.Errorf("timed policy has budget %+v and break %+v", access.SharedBudget, access.BreakRule)
		}
	}
	if got := registry.BreakRules()[configTestSID]; got != wantBreak {
		t.Errorf("child break rule = %+v, want %+v", got, wantBreak)
	}

	writer, ok := registry.Match(configTestSID, configTestWriter)
	if !ok || writer.Policy != nil {
		t.Error("writer should have an unrestricted allowlist entry")
	}

	fridayNoon := time.Date(2026, time.November, 27, 12, 0, 0, 0, time.UTC)
	if game.Policy.Schedule.Allows(fridayNoon) {
		t.Error("game was allowed before its weekday window")
	}
	if !game.Policy.Schedule.Allows(fridayNoon.Add(2 * time.Hour)) {
		t.Error("game was blocked at the start of its weekday window")
	}
	if !game.Policy.Schedule.Allows(fridayNoon.AddDate(0, 0, 1)) {
		t.Error("game was blocked during its weekend window")
	}
}

func TestLoadRegistryRejectsInvalidProfiles(t *testing.T) {
	tests := []struct {
		name  string
		input string
	}{
		{
			"invalid clock time",
			strings.Replace(validProfileJSON, `"14:00"`, `"14:60"`, 1),
		},
		{
			"negative budget",
			strings.Replace(validProfileJSON, `"weekday_minutes": 120`, `"weekday_minutes": -1`, 1),
		},
		{
			"negative app limit",
			strings.Replace(validProfileJSON, `"app_limit_minutes": 0`, `"app_limit_minutes": -1`, 1),
		},
		{
			"time-limited app without shared budget",
			strings.Replace(validProfileJSON,
				`"daily_budget": {"weekday_minutes": 120, "weekend_minutes": 180},`, "", 1),
		},
		{
			"invalid break duration",
			strings.Replace(validProfileJSON, `"duration_minutes": 10`, `"duration_minutes": 0`, 1),
		},
		{
			"path assigned to multiple apps",
			strings.Replace(validProfileJSON,
				`C:\\Games\\Second\\game.exe`, `C:\\Games\\Example\\game.exe`, 1),
		},
		{
			"unknown field",
			strings.Replace(validProfileJSON, `"weekday_minutes"`, `"workday_minutes"`, 1),
		},
		{"second JSON document", validProfileJSON + `{}`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			registry, err := LoadRegistry(strings.NewReader(tt.input))
			if err == nil || registry != nil {
				t.Errorf("LoadRegistry = (%v, %v), want error and no registry", registry, err)
			}
		})
	}
}
