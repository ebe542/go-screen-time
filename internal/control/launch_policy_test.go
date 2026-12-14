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
	const emptyChild = "S-1-5-21-100-200-300-1099"
	registry, err := managedapps.NewRegistry([]managedapps.ChildProfile{
		profile,
		{SID: emptyChild},
	})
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
	assertLaunchGrants := func(at time.Time, wantApps []string) {
		t.Helper()
		grants, err := controller.BuildLaunchGrants(at)
		if err != nil {
			t.Fatalf("build launch grants: %v", err)
		}
		apps := slices.Clone(grants[childSID])
		slices.Sort(apps)
		if !slices.Equal(apps, wantApps) {
			t.Errorf("launch grants for %s = %v, want %v", childSID, apps, wantApps)
		}
		if empty := grants[emptyChild]; len(grants) != 2 || empty == nil || len(empty) != 0 {
			t.Errorf("launch grants = %#v, want an explicit empty slice for %s", grants, emptyChild)
		}
	}

	assertLaunchPolicy(start, true)
	assertLaunchGrants(start, []string{"game-a", "game-b", "writer"})
	assertControllerDecision(t, controller, 0, gameA, managedapps.AccessAllowed)
	assertControllerDecision(t, controller, 1, writer, managedapps.AccessAllowed)
	exhaustedAt := start.Add(time.Minute)
	assertLaunchPolicy(exhaustedAt, false)
	assertLaunchGrants(exhaustedAt, []string{"game-b", "writer"})
	if _, ok := active.Registry().Match(childSID, gameA); !ok {
		t.Fatal("building a launch policy removed an app from the active configuration")
	}
	if err := store.GrantBonus(childSID, "game-a", exhaustedAt, time.Minute); err != nil {
		t.Fatalf("grant app bonus: %v", err)
	}
	assertLaunchPolicy(exhaustedAt, true)
	assertLaunchGrants(exhaustedAt, []string{"game-a", "game-b", "writer"})
}

func TestMonitoredLaunchGrantsFollowActiveHelper(t *testing.T) {
	store := openControllerStore(t, filepath.Join(t.TempDir(), "usage.db"))
	t.Cleanup(func() { _ = store.Close() })
	controller, err := NewController(testControllerConfig(t), store, 15*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	intake := NewObservationIntake(controller)
	first := ObservationConnection{ID: 1, SessionID: "12", SID: childSID}
	background := ObservationConnection{ID: 2, SessionID: "13", SID: childSID}
	reconnected := ObservationConnection{ID: 3, SessionID: "12", SID: childSID}
	if err := intake.SetActiveSession(first.SessionID, start); err != nil {
		t.Fatal(err)
	}

	unrestricted := []string{"writer"}
	all := []string{"game-a", "game-b", "writer"}
	assertGrants := func(second int, want []string) {
		t.Helper()
		at := start.Add(time.Duration(second) * time.Second)
		grants, err := controller.BuildMonitoredLaunchGrants(at, intake.MonitoredChildSID())
		if err != nil {
			t.Fatal(err)
		}
		got := slices.Clone(grants[childSID])
		slices.Sort(got)
		if len(grants) != 1 || !slices.Equal(got, want) {
			t.Errorf("grants at +%ds = %v, want %v", second, grants, want)
		}
	}

	assertGrants(0, unrestricted)
	if err := intake.Connect(background, start); err != nil {
		t.Fatal(err)
	}
	assertIntakeDecision(t, intake, background, 1, "")
	assertGrants(1, unrestricted)

	if err := intake.Connect(first, start.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	assertGrants(2, unrestricted)
	assertIntakeDecision(t, intake, first, 3, managedapps.AccessAllowed)
	assertGrants(3, all)

	if err := intake.Disconnect(first.ID, start.Add(4*time.Second)); err != nil {
		t.Fatal(err)
	}
	assertGrants(4, unrestricted)

	if err := intake.Connect(reconnected, start.Add(5*time.Second)); err != nil {
		t.Fatal(err)
	}
	assertGrants(5, unrestricted)
	assertIntakeDecision(t, intake, reconnected, 6, managedapps.AccessAllowed)
	assertGrants(6, all)
}
