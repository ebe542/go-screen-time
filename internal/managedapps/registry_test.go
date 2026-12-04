package managedapps

import (
	"slices"
	"testing"
	"time"

	"github.com/ebe542/go-screen-time/internal/policy"
)

func TestRegistryWithAppLimitOverrides(t *testing.T) {
	const writerPath = `C:\School\writer.exe`
	base, err := NewRegistry([]ChildProfile{
		{SID: childASID, Apps: []App{
			{ID: "game", ExecutablePaths: []string{gamePath, launcherPath}, Policy: &policy.AppAccessPolicy{
				AppLimit: &policy.AppDailyLimit{Limit: 30 * time.Minute},
			}},
			{ID: "writer", ExecutablePaths: []string{writerPath}},
		}},
		{SID: childBSID, Apps: []App{{ID: "game", ExecutablePaths: []string{gamePath}, Policy: &policy.AppAccessPolicy{
			AppLimit: &policy.AppDailyLimit{Limit: time.Hour},
		}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	active, err := base.WithAppLimitOverrides([]policy.AppLimitOverride{
		{ChildID: childASID, AppID: "game", Limit: 0},
		{ChildID: childASID, AppID: "removed", Limit: time.Minute},
		{ChildID: childASID, AppID: "writer", Limit: time.Minute},
		{ChildID: unknownSID, AppID: "game", Limit: time.Minute},
	})
	if err != nil {
		t.Fatalf("apply saved overrides: %v", err)
	}
	for _, tt := range []struct {
		registry   *Registry
		sid        string
		executable string
		want       time.Duration
	}{
		{base, childASID, gamePath, 30 * time.Minute},
		{active, childASID, gamePath, 0},
		{active, childASID, launcherPath, 0},
		{active, childBSID, gamePath, time.Hour},
	} {
		assignment, ok := tt.registry.Match(tt.sid, tt.executable)
		if !ok || assignment.Policy == nil || assignment.Policy.AppLimit == nil || assignment.Policy.AppLimit.Limit != tt.want {
			t.Errorf("match %q/%q = %+v, want limit %s", tt.sid, tt.executable, assignment, tt.want)
		}
	}
	profile, found := active.Profile(childASID)
	if !found || len(profile.Apps) != 2 {
		t.Fatalf("active profile = %+v, want two apps", profile)
	}
	game, writer := profile.Apps[0], profile.Apps[1]
	if game.Policy == nil || game.Policy.AppLimit == nil || game.Policy.AppLimit.Limit != 0 || writer.Policy != nil {
		t.Errorf("active profile = %+v, want overridden game and unrestricted writer", profile)
	}
}

func TestRegistryProfileReturnsActiveRulesForOneChild(t *testing.T) {
	const writerPath = `C:\School\writer.exe`
	breakRule := policy.BreakRule{After: 45 * time.Minute, Duration: 10 * time.Minute}
	snapshotLimit := 30 * time.Minute
	configured := &policy.AppAccessPolicy{
		AppLimit:     &policy.AppDailyLimit{Limit: snapshotLimit},
		SharedBudget: policy.DailyBudget{WeekdayLimit: time.Hour, WeekendLimit: 2 * time.Hour},
	}
	registry, err := NewRegistry([]ChildProfile{
		{SID: childASID, BreakRule: breakRule, Apps: []App{
			{ID: "game", ExecutablePaths: []string{gamePath, launcherPath}, Policy: configured},
			{ID: "writer", ExecutablePaths: []string{writerPath}},
		}},
		{SID: childBSID},
	})
	if err != nil {
		t.Fatalf("create registry: %v", err)
	}
	got, ok := registry.Profile(childASID)
	if !ok || got.SID != childASID || got.BreakRule != breakRule || len(got.Apps) != 2 {
		t.Fatalf("profile = %+v, found = %t, want both apps and the child's break rule", got, ok)
	}
	game, writer := got.Apps[0], got.Apps[1]
	if game.ID != "game" || !slices.Equal(game.ExecutablePaths, []string{gamePath, launcherPath}) ||
		game.Policy == nil || game.Policy.AppLimit == nil || game.Policy.AppLimit.Limit != snapshotLimit ||
		game.Policy.SharedBudget != configured.SharedBudget || game.Policy.BreakRule != breakRule {
		t.Fatalf("game rule = %+v, want the active game policy and both paths", game)
	}
	if writer.ID != "writer" || writer.Policy != nil || !slices.Equal(writer.ExecutablePaths, []string{writerPath}) {
		t.Errorf("writer rule = %+v, want an unrestricted app", writer)
	}
	if empty, ok := registry.Profile(childBSID); !ok || empty.SID != childBSID || len(empty.Apps) != 0 {
		t.Errorf("empty child profile = %+v, found = %t", empty, ok)
	}
	if _, ok := registry.Profile(unknownSID); ok {
		t.Error("an unknown SID returned a profile")
	}

	game.ExecutablePaths[0] = writerPath
	game.Policy.AppLimit.Limit = 0
	active, ok := registry.Match(childASID, gamePath)
	if !ok || active.Policy == nil || active.Policy.AppLimit == nil || active.Policy.AppLimit.Limit != snapshotLimit {
		t.Fatalf("editing the returned profile changed the active assignment: %+v", active)
	}
	again, _ := registry.Profile(childASID)
	if again.Apps[0].ExecutablePaths[0] != gamePath || again.Apps[0].Policy.AppLimit.Limit != snapshotLimit {
		t.Error("editing the returned profile changed the stored profile")
	}
}

const (
	childASID  = "S-1-5-21-100-200-300-1001"
	childBSID  = "S-1-5-21-100-200-300-1002"
	unknownSID = "S-1-5-21-100-200-300-1003"

	gamePath     = `C:\Games\Example\game.exe`
	launcherPath = `C:\Games\Example\launcher.exe`
)

func TestRegistryMatchesAppsWithinChildProfile(t *testing.T) {
	registry, err := NewRegistry([]ChildProfile{
		{
			SID: childASID,
			Apps: []App{
				{
					ID:              "example-game",
					ExecutablePaths: []string{gamePath, launcherPath},
					Policy: &policy.AppAccessPolicy{
						AppLimit: &policy.AppDailyLimit{Limit: 30 * time.Minute},
					},
				},
			},
		},
		{
			SID: childBSID,
			Apps: []App{
				{
					ID:              "example-game",
					ExecutablePaths: []string{gamePath},
					Policy: &policy.AppAccessPolicy{
						AppLimit: &policy.AppDailyLimit{Limit: time.Hour},
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("create registry: %v", err)
	}

	tests := []struct {
		name  string
		sid   string
		path  string
		limit time.Duration
	}{
		{"game for first child", childASID, gamePath, 30 * time.Minute},
		{"same executable for second child", childBSID, gamePath, time.Hour},
		{"launcher shares the game rule", childASID, launcherPath, 30 * time.Minute},
		{"same path with different case", childASID, `c:\games\EXAMPLE\GAME.EXE`, 30 * time.Minute},
		{"launcher belongs only to first profile", childBSID, launcherPath, 0},
		{"same filename in a different directory", childASID, `C:\Other\game.exe`, 0},
		{"account without a child profile", unknownSID, gamePath, 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, found := registry.Match(tt.sid, tt.path)
			if tt.limit == 0 {
				if found {
					t.Errorf("unexpected match: %+v", got)
				}
				return
			}
			if !found {
				t.Fatal("expected a matching app")
			}
			if got.ChildID != tt.sid || got.AppID != "example-game" {
				t.Errorf("matched child and app = (%q, %q)", got.ChildID, got.AppID)
			}
			if got.Policy == nil || got.Policy.AppLimit == nil || got.Policy.AppLimit.Limit != tt.limit {
				t.Errorf("matched policy = %+v, want app limit %s", got.Policy, tt.limit)
			}
		})
	}
}

func TestNewRegistryRejectsAmbiguousExecutablePaths(t *testing.T) {
	_, err := NewRegistry([]ChildProfile{
		{
			SID: childASID,
			Apps: []App{
				{ID: "app-a", ExecutablePaths: []string{gamePath}},
				{ID: "app-b", ExecutablePaths: []string{`c:\games\example\GAME.EXE`}},
			},
		},
	})
	if err == nil {
		t.Fatal("expected an error for a path assigned to two apps in one profile")
	}
}

func TestNewRegistryRejectsNonAbsoluteExecutablePaths(t *testing.T) {
	for _, path := range []string{`game.exe`, `Games\game.exe`, `C:game.exe`} {
		t.Run(path, func(t *testing.T) {
			_, err := NewRegistry([]ChildProfile{
				{
					SID: childASID,
					Apps: []App{
						{ID: "app-a", ExecutablePaths: []string{path}},
					},
				},
			})
			if err == nil {
				t.Errorf("expected an error for non-absolute path %q", path)
			}
		})
	}
}
func TestRegistryUsesChildBreakRuleForEachTimedApp(t *testing.T) {
	rule := policy.BreakRule{After: 45 * time.Minute, Duration: 10 * time.Minute}
	firstOldRule := policy.BreakRule{After: 30 * time.Minute, Duration: 5 * time.Minute}
	secondOldRule := policy.BreakRule{After: time.Hour, Duration: 15 * time.Minute}

	firstPolicy := &policy.AppAccessPolicy{BreakRule: firstOldRule}
	secondPolicy := &policy.AppAccessPolicy{BreakRule: secondOldRule}
	const writerPath = `C:\School\writer.exe`

	registry, err := NewRegistry([]ChildProfile{{
		SID:       childASID,
		BreakRule: rule,
		Apps: []App{
			{ID: "game", ExecutablePaths: []string{gamePath}, Policy: firstPolicy},
			{ID: "launcher", ExecutablePaths: []string{launcherPath}, Policy: secondPolicy},
			{ID: "writer", ExecutablePaths: []string{writerPath}},
		},
	}})
	if err != nil {
		t.Fatalf("create registry: %v", err)
	}

	for _, executable := range []string{gamePath, launcherPath} {
		got, found := registry.Match(childASID, executable)
		if !found || got.Policy == nil {
			t.Fatalf("timed app %q did not match", executable)
		}
		if got.Policy.BreakRule != rule {
			t.Errorf("break rule for %q = %+v, want %+v", executable, got.Policy.BreakRule, rule)
		}
	}

	writer, found := registry.Match(childASID, writerPath)
	if !found || writer.Policy != nil {
		t.Errorf("writer = (%+v, %t), want an unrestricted entry", writer, found)
	}
	if firstPolicy.BreakRule != firstOldRule || secondPolicy.BreakRule != secondOldRule {
		t.Error("building the registry modified the supplied app policies")
	}
}
