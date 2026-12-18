package managedapps

import (
	"encoding/xml"
	"slices"
	"testing"
)

func TestValidateLaunchAppEnrollment(t *testing.T) {
	const child = "S-1-5-21-100-200-300-1001"
	const otherChild = "S-1-5-21-100-200-300-1002"
	const writer = `C:\School\writer.exe`
	const helper = `C:\School\writer-helper.exe`
	registry, err := NewRegistry([]ChildProfile{
		{SID: child, Apps: []App{{ID: "writer", ExecutablePaths: []string{writer, helper}}}},
		{SID: otherChild},
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, tt := range []struct {
		name  string
		sid   string
		id    string
		paths []string
		valid bool
	}{
		{name: "exact paths", sid: child, id: "writer", paths: []string{writer, helper}, valid: true},
		{name: "same paths in different order and casing", sid: child, id: "writer",
			paths: []string{"c:/school/WRITER-HELPER.exe", "c:/school/writer.exe"}, valid: true},
		{name: "missing enrolled path", sid: child, id: "writer", paths: []string{writer}},
		{name: "additional executable path", sid: child, id: "writer", paths: []string{writer, helper, `C:\School\other.exe`}},
		{name: "different path for known app", sid: child, id: "writer", paths: []string{writer, `C:\Other\writer-helper.exe`}},
		{name: "duplicate path", sid: child, id: "writer", paths: []string{writer, writer}},
		{name: "relative executable path", sid: child, id: "writer", paths: []string{writer, "writer-helper.exe"}},
		{name: "unknown app", sid: child, id: "unknown", paths: []string{writer, helper}},
		{name: "app enrolled for another child", sid: otherChild, id: "writer", paths: []string{writer, helper}},
		{name: "unknown child", sid: "S-1-5-21-100-200-300-1003", id: "writer", paths: []string{writer, helper}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := registry.ValidateLaunchAppEnrollment(tt.sid, tt.id, tt.paths)
			if (err == nil) != tt.valid {
				t.Errorf("validate launch app enrollment = %v, want valid = %t", err, tt.valid)
			}
		})
	}
}

func TestResolveLaunchAppPaths(t *testing.T) {
	const child = "S-1-5-21-100-200-300-1001"
	const otherChild = "S-1-5-21-100-200-300-1002"
	const writer = `C:\Program Files\Writer\writer.exe`
	const writerHelper = `C:\Program Files\Writer\helper.exe`
	registry, err := NewRegistry([]ChildProfile{
		{SID: child, Apps: []App{
			{ID: "writer", ExecutablePaths: []string{writer, writerHelper}},
		}},
		{SID: otherChild, Apps: []App{
			{ID: "reader", ExecutablePaths: []string{`C:\Program Files\Reader\reader.exe`}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, tt := range []struct {
		name    string
		sid     string
		appIDs  []string
		want    []string
		wantErr bool
	}{
		{name: "known app includes all paths", sid: child, appIDs: []string{"writer"}, want: []string{writer, writerHelper}},
		{name: "empty grant list", sid: child},
		{name: "unknown child with empty list", sid: "S-1-5-21-100-200-300-1003", wantErr: true},
		{name: "unknown app rejects whole list", sid: child, appIDs: []string{"writer", "unknown"}, wantErr: true},
		{name: "other child's app is rejected", sid: child, appIDs: []string{"reader"}, wantErr: true},
		{name: "raw path is rejected", sid: child, appIDs: []string{writer}, wantErr: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := registry.ResolveLaunchAppPaths(tt.sid, tt.appIDs)
			if (err != nil) != tt.wantErr || !slices.Equal(got, tt.want) {
				t.Fatalf("ResolveLaunchAppPaths(%q, %q) = (%q, %v), want paths %q and error = %t",
					tt.sid, tt.appIDs, got, err, tt.want, tt.wantErr)
			}
		})
	}
}

func TestBuildGrantedLaunchPolicyXML(t *testing.T) {
	const child = "S-1-5-21-100-200-300-1001"
	const otherChild = "S-1-5-21-100-200-300-1002"
	const unknownChild = "S-1-5-21-100-200-300-1003"
	const explorer = `%WINDIR%\explorer.exe`
	const writer = `C:\School\writer.exe`
	const helper = `C:\School\helper.exe`
	const reader = `C:\School\reader.exe`
	baseline := []string{explorer}
	registry, err := NewRegistry([]ChildProfile{
		{SID: child, Apps: []App{
			{ID: "writer", ExecutablePaths: []string{writer, helper}},
			{ID: "reader", ExecutablePaths: []string{reader}},
		}},
		{SID: otherChild, Apps: []App{{ID: "reader", ExecutablePaths: []string{reader}}}},
	})
	if err != nil {
		t.Fatal(err)
	}

	t.Run("full snapshot", func(t *testing.T) {
		data, err := BuildGrantedLaunchPolicyXML(registry, baseline, map[string][]string{
			child: {"writer"}, otherChild: {},
		})
		if err != nil {
			t.Fatal(err)
		}
		var document launchPolicyXML
		if err := xml.Unmarshal(data, &document); err != nil {
			t.Fatal(err)
		}
		want := map[string][]string{
			child:      {explorer, writer, helper},
			otherChild: {explorer},
		}
		for _, collection := range document.Collections {
			if collection.Type != "Exe" {
				continue
			}
			for _, rule := range collection.Rules {
				if rule.Action != "Deny" {
					continue
				}
				expected, ok := want[rule.SID]
				var paths []string
				for _, exception := range rule.Exceptions {
					paths = append(paths, exception.Path)
				}
				slices.Sort(paths)
				slices.Sort(expected)
				if !ok || !slices.Equal(paths, expected) {
					t.Errorf("EXE exceptions for %q = %q, want %q", rule.SID, paths, expected)
				}
				delete(want, rule.SID)
			}
		}
		if len(want) != 0 {
			t.Fatalf("missing EXE rules for %v", want)
		}
	})

	for _, tt := range []struct {
		name   string
		grants map[string][]string
	}{
		{name: "missing child", grants: map[string][]string{child: {"writer"}}},
		{name: "unknown child replaces known child", grants: map[string][]string{child: {"writer"}, unknownChild: {}}},
		{name: "extra child", grants: map[string][]string{child: {"writer"}, otherChild: {}, unknownChild: {}}},
		{name: "unknown app", grants: map[string][]string{child: {"writer"}, otherChild: {"writer"}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			data, err := BuildGrantedLaunchPolicyXML(registry, baseline, tt.grants)
			if err == nil || len(data) != 0 {
				t.Fatalf("BuildGrantedLaunchPolicyXML() = (%q, %v), want an error and no candidate policy", data, err)
			}
		})
	}
}
