package managedapps

import (
	"encoding/xml"
	"slices"
	"testing"
)

func TestBuildLaunchPolicyXMLChangesOnlySelectedChildExceptions(t *testing.T) {
	const firstSID = "S-1-5-21-100-200-300-1001"
	const secondSID = "S-1-5-21-100-200-300-1002"
	const winver = `C:\Windows\System32\winver.exe`
	const school = `C:\School\Reader.exe`
	baseline := []string{`%WINDIR%\explorer.exe`, `%WINDIR%\System32\dwm.exe`}
	registry, err := NewRegistry([]ChildProfile{
		{SID: firstSID},
		{SID: secondSID, Apps: []App{{ID: "reader", ExecutablePaths: []string{school}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	withWinver, err := registry.WithChildProfile(ChildProfile{
		SID: firstSID, Apps: []App{{ID: "winver", ExecutablePaths: []string{winver}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	withoutWinver, err := withWinver.WithChildProfile(ChildProfile{SID: firstSID})
	if err != nil {
		t.Fatal(err)
	}

	type testPath struct {
		Path string `xml:"Path,attr"`
	}
	type testRule struct {
		ID         string     `xml:"Id,attr"`
		SID        string     `xml:"UserOrGroupSid,attr"`
		Action     string     `xml:"Action,attr"`
		Conditions []testPath `xml:"Conditions>FilePathCondition"`
		Exceptions []testPath `xml:"Exceptions>FilePathCondition"`
	}
	type testPublisherCondition struct {
		Publisher string `xml:"PublisherName,attr"`
		Product   string `xml:"ProductName,attr"`
		Binary    string `xml:"BinaryName,attr"`
		Version   struct {
			Low  string `xml:"LowSection,attr"`
			High string `xml:"HighSection,attr"`
		} `xml:"BinaryVersionRange"`
	}
	type testPublisherRule struct {
		ID         string                   `xml:"Id,attr"`
		SID        string                   `xml:"UserOrGroupSid,attr"`
		Action     string                   `xml:"Action,attr"`
		Conditions []testPublisherCondition `xml:"Conditions>FilePublisherCondition"`
	}
	type testCollection struct {
		Type           string              `xml:"Type,attr"`
		Mode           string              `xml:"EnforcementMode,attr"`
		Rules          []testRule          `xml:"FilePathRule"`
		PublisherRules []testPublisherRule `xml:"FilePublisherRule"`
	}
	var ruleIDs = make(map[string]string)
	var appxRuleID string
	for _, step := range []struct {
		name         string
		registry     *Registry
		firstAllowed []string
	}{
		{"before grant", registry, baseline},
		{"after grant", withWinver, append(slices.Clone(baseline), winver)},
		{"after revoke", withoutWinver, baseline},
	} {
		t.Run(step.name, func(t *testing.T) {
			data, err := BuildLaunchPolicyXML(step.registry, baseline)
			if err != nil {
				t.Fatal(err)
			}
			var document struct {
				XMLName     xml.Name         `xml:"AppLockerPolicy"`
				Version     string           `xml:"Version,attr"`
				Collections []testCollection `xml:"RuleCollection"`
			}
			if err := xml.Unmarshal(data, &document); err != nil {
				t.Fatal(err)
			}
			var exe, appx testCollection
			for _, collection := range document.Collections {
				switch collection.Type {
				case "Exe":
					exe = collection
				case "Appx":
					appx = collection
				}
			}
			if document.Version != "1" || exe.Mode != "AuditOnly" || len(exe.Rules) != 3 {
				t.Fatalf("version = %q, EXE collection = %+v, want an AuditOnly collection with three rules", document.Version, exe)
			}
			wantPaths := map[string][]string{
				"S-1-1-0": nil,
				firstSID:  step.firstAllowed,
				secondSID: append(slices.Clone(baseline), school),
			}
			for _, rule := range exe.Rules {
				want, ok := wantPaths[rule.SID]
				if !ok {
					t.Errorf("unexpected or repeated rule SID %q", rule.SID)
					continue
				}
				delete(wantPaths, rule.SID)
				wantAction := "Deny"
				if rule.SID == "S-1-1-0" {
					wantAction = "Allow"
				}
				if rule.Action != wantAction || !slices.Equal(rule.Conditions, []testPath{{Path: "*"}}) {
					t.Errorf("rule for %s = %+v, want %s on all paths", rule.SID, rule, wantAction)
				}
				var exceptions []string
				for _, path := range rule.Exceptions {
					exceptions = append(exceptions, path.Path)
				}
				if !slices.Equal(slices.Sorted(slices.Values(exceptions)), slices.Sorted(slices.Values(want))) {
					t.Errorf("exceptions for %s = %v, want %v", rule.SID, exceptions, want)
				}
				if rule.ID == "" {
					t.Errorf("missing ID for %s", rule.SID)
				}
				if id, exists := ruleIDs[rule.SID]; exists && id != rule.ID {
					t.Errorf("rule ID for %s changed from %s to %s", rule.SID, id, rule.ID)
				}
				ruleIDs[rule.SID] = rule.ID
			}
			if len(document.Collections) != 2 || appx.Mode != "AuditOnly" || len(appx.Rules) != 0 || len(appx.PublisherRules) != 1 {
				t.Fatalf("collections = %+v, want one EXE and one AuditOnly Appx collection", document.Collections)
			}
			publisher := appx.PublisherRules[0]
			if publisher.ID == "" || publisher.SID != "S-1-1-0" || publisher.Action != "Allow" || len(publisher.Conditions) != 1 {
				t.Fatalf("Appx rule = %+v, want a publisher allow rule for Everyone", publisher)
			}
			condition := publisher.Conditions[0]
			if condition.Publisher != "*" || condition.Product != "*" || condition.Binary != "*" ||
				condition.Version.Low != "0.0.0.0" || condition.Version.High != "*" {
				t.Errorf("Appx condition = %+v, want all signed packages and versions", condition)
			}
			if appxRuleID != "" && publisher.ID != appxRuleID {
				t.Errorf("Appx rule ID changed from %s to %s", appxRuleID, publisher.ID)
			}
			appxRuleID = publisher.ID
		})
	}
}
