package control

import (
	"encoding/xml"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/ebe542/go-screen-time/internal/managedapps"
	"github.com/ebe542/go-screen-time/internal/policy"
)

func TestControllerLaunchPolicyTracksBudgetAndBonus(t *testing.T) {
	base := testControllerConfig(t)
	profile, ok := base.Profile(childSID)
	if !ok {
		t.Fatal("missing test child profile")
	}
	for i := range profile.Apps {
		if profile.Apps[i].ID == "game-a" {
			profile.Apps[i].Policy.AppLimit = &policy.AppDailyLimit{Limit: time.Minute}
		}
	}
	registry, err := base.WithChildProfile(profile)
	if err != nil {
		t.Fatal(err)
	}
	store := openControllerStore(t, filepath.Join(t.TempDir(), "usage.db"))
	t.Cleanup(func() { _ = store.Close() })
	active := NewActiveChildRules(registry, nil)
	controller, err := NewControllerWithActiveRules(active, store, 2*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	const explorer = `%WINDIR%\explorer.exe`
	assertLaunchPolicy := func(at time.Time, wantGame bool) {
		t.Helper()
		data, err := controller.BuildLaunchPolicyXML([]string{explorer}, at)
		if err != nil {
			t.Fatalf("build launch policy: %v", err)
		}
		var document struct {
			Rules []struct {
				SID        string `xml:"UserOrGroupSid,attr"`
				Exceptions []struct {
					Path string `xml:"Path,attr"`
				} `xml:"Exceptions>FilePathCondition"`
			} `xml:"RuleCollection>FilePathRule"`
		}
		if err := xml.Unmarshal(data, &document); err != nil {
			t.Fatalf("read launch policy XML: %v", err)
		}
		for _, rule := range document.Rules {
			if rule.SID != childSID {
				continue
			}
			var paths []string
			for _, exception := range rule.Exceptions {
				paths = append(paths, exception.Path)
			}
			if slices.Contains(paths, gameA) != wantGame {
				t.Errorf("launch exceptions = %v, want game A present = %t", paths, wantGame)
			}
			for _, path := range []string{explorer, gameB, writer} {
				if !slices.Contains(paths, path) {
					t.Errorf("launch exceptions = %v, missing %q", paths, path)
				}
			}
			return
		}
		t.Fatal("launch policy omitted the child rule")
	}

	assertLaunchPolicy(start, true)
	assertControllerDecision(t, controller, 0, gameA, managedapps.AccessAllowed)
	assertControllerDecision(t, controller, 1, writer, managedapps.AccessAllowed)
	exhaustedAt := start.Add(time.Minute)
	assertLaunchPolicy(exhaustedAt, false)
	if _, ok := active.Registry().Match(childSID, gameA); !ok {
		t.Fatal("building a launch policy removed an app from the active configuration")
	}
	if err := store.GrantBonus(childSID, "game-a", exhaustedAt, time.Minute); err != nil {
		t.Fatalf("grant app bonus: %v", err)
	}
	assertLaunchPolicy(exhaustedAt, true)
}
