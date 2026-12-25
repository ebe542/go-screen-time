package main

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ebe542/go-screen-time/internal/control"
	"github.com/ebe542/go-screen-time/internal/managedapps"
	"github.com/ebe542/go-screen-time/internal/observationpipe"
	"github.com/ebe542/go-screen-time/internal/storage/sqlite"
)

func TestRunLaunchPolicyBrokerStartsDirectlyFromRulesDatabase(t *testing.T) {
	const child = "S-1-5-21-100-200-300-1001"
	const writer = `C:\School\writer.exe`
	const baseline = `%WINDIR%\explorer.exe`
	profiles := []managedapps.ChildProfile{{
		SID: child, Apps: []managedapps.App{{ID: "writer", ExecutablePaths: []string{writer}}},
	}}
	registry, err := managedapps.NewRegistry(profiles)
	if err != nil {
		t.Fatal(err)
	}
	rules, err := control.NewActiveChildRules(registry, nil).ChildRules(child)
	if err != nil {
		t.Fatal(err)
	}

	settings := sqlite.BrokerSettings{ExeEnforcementMode: "Enabled", Baseline: []string{baseline}}
	observation := sqlite.ObservationSettings{
		Parents: &sqlite.ParentSettings{
			AllowedSIDs: []string{"S-1-5-21-100-200-300-1002"}, PasswordVerifier: "test-verifier",
		},
		Bonus: &sqlite.BonusSettings{
			PCID: "test-pc", PCPrivateKeyFile: `C:\Keys\pc.key`,
			TrustedParentKeyFiles: []string{`C:\Keys\parent.pub`},
		},
	}
	for _, tt := range []struct {
		name        string
		createDB    bool
		broker      bool
		observation bool
	}{
		{name: "initialized", createDB: true, broker: true, observation: true},
		{name: "missing observation settings", createDB: true, broker: true},
		{name: "missing broker settings", createDB: true},
		{name: "missing database"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "rules.db")
			if tt.createDB {
				db, err := sqlite.OpenRuleDatabase(path)
				if err != nil {
					t.Fatal(err)
				}
				if tt.observation {
					err = db.Initialize(profiles, settings, observation)
				} else {
					err = db.ImportProfiles(profiles)
					if err == nil && tt.broker {
						err = db.SaveBrokerSettings(settings)
					}
				}
				if err := errors.Join(err, db.Close()); err != nil {
					t.Fatal(err)
				}
			}

			served, ready := false, false
			serveErr := errors.New("test broker stopped")
			err := runLaunchPolicyBroker(context.Background(), "", path, func() {
				ready = true
			}, func(ctx context.Context, signalReady func(), build func(map[string][]string, map[string]string) ([]byte, error),
				_ func(context.Context, observationpipe.HelperLossCloseRequest) error,
				_ func(context.Context, observationpipe.HelperRestartRequest) error,
				readRules func(context.Context) ([]managedapps.ChildProfile, error),
				_ func(context.Context, control.AppLimitUpdate) (control.ChildRules, error),
				_ func(context.Context, control.ChildAppRuleCreate) (control.ChildRules, error),
				_ func(context.Context, control.ChildAppRuleEdit) (control.ChildRules, error),
				_ func(context.Context, control.ChildAppRuleDelete) (control.ChildRules, error),
				readObservationSettings func(context.Context) (json.RawMessage, error)) error {
				served = true
				if readRules == nil {
					t.Fatal("SQLite broker did not expose a rule reader")
				}
				if got, err := readRules(ctx); err != nil || !reflect.DeepEqual(got, profiles) {
					t.Fatalf("broker profiles = %+v, error = %v, want the stored profiles", got, err)
				}
				if readObservationSettings == nil {
					t.Fatal("SQLite broker did not expose observation settings")
				}
				payload, err := readObservationSettings(ctx)
				if tt.observation {
					var got sqlite.ObservationSettings
					if err != nil || json.Unmarshal(payload, &got) != nil || !reflect.DeepEqual(got, observation) {
						t.Fatalf("read observation settings: %v, want the stored settings", err)
					}
				} else if err == nil || len(payload) != 0 {
					t.Fatal("read of missing observation settings must fail without a payload")
				}
				xml, err := build(map[string][]string{child: {"writer"}}, map[string]string{child: rules.Revision})
				if err != nil || !bytes.Contains(xml, []byte(`Type="Exe" EnforcementMode="Enabled"`)) ||
					!bytes.Contains(xml, []byte(baseline)) || !bytes.Contains(xml, []byte(writer)) {
					t.Fatalf("policy = %q, error = %v, want stored mode, baseline and writer grant", xml, err)
				}
				signalReady()
				return serveErr
			}, nil, nil)
			if tt.broker {
				if !served || !ready || !errors.Is(err, serveErr) {
					t.Fatalf("served = %t, ready = %t, error = %v, want broker startup without JSON", served, ready, err)
				}
			} else if err == nil || served || ready {
				t.Fatalf("served = %t, ready = %t, error = %v, want rejection before serving", served, ready, err)
			}
			if !tt.createDB {
				if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("missing database was modified or created: %v", err)
				}
			}
		})
	}
}

func TestRunLaunchPolicyBrokerLoadsRuleDatabaseBeforeServing(t *testing.T) {
	const child = "S-1-5-21-100-200-300-1001"
	const writer = `C:\School\writer.exe`
	var profiles []managedapps.ChildProfile
	if err := json.Unmarshal([]byte(`[{
		"SID": "S-1-5-21-100-200-300-1001",
		"Apps": [{
			"ID": "writer",
			"ExecutablePaths": ["C:\\School\\writer.exe"],
			"Policy": {
				"AppLimit": {"Limit": 600000000000},
				"Schedule": {"WeekdayWindows": [{"start_minute": 840, "end_minute": 1140}]}
			}
		}]
	}]`), &profiles); err != nil {
		t.Fatal(err)
	}
	for _, state := range []string{"initialized", "empty snapshot", "missing file"} {
		t.Run(state, func(t *testing.T) {
			dir := t.TempDir()
			rulesPath := filepath.Join(dir, "rules.db")
			if state != "missing file" {
				db, err := sqlite.OpenRuleDatabase(rulesPath)
				if err != nil {
					t.Fatal(err)
				}
				if state == "initialized" {
					err = db.ImportProfiles(profiles)
				}
				closeErr := db.Close()
				if err != nil || closeErr != nil {
					t.Fatalf("prepare rules: import = %v, close = %v", err, closeErr)
				}
			}

			configPath := filepath.Join(dir, "broker.json")
			config, err := json.Marshal(map[string]any{
				"baseline": []string{`%WINDIR%\explorer.exe`},
				"rules_db": rulesPath,
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(configPath, config, 0o600); err != nil {
				t.Fatal(err)
			}

			serveErr := errors.New("test broker stopped")
			served, ready := false, false
			err = runLaunchPolicyBroker(context.Background(), configPath, "", func() {
				ready = true
			}, func(_ context.Context, signalReady func(), build func(map[string][]string, map[string]string) ([]byte, error),
				_ func(context.Context, observationpipe.HelperLossCloseRequest) error,
				_ func(context.Context, observationpipe.HelperRestartRequest) error,
				readRules func(context.Context) ([]managedapps.ChildProfile, error),
				updateLimit func(context.Context, control.AppLimitUpdate) (control.ChildRules, error),
				createApp func(context.Context, control.ChildAppRuleCreate) (control.ChildRules, error),
				editApp func(context.Context, control.ChildAppRuleEdit) (control.ChildRules, error),
				deleteApp func(context.Context, control.ChildAppRuleDelete) (control.ChildRules, error),
				readObservationSettings func(context.Context) (json.RawMessage, error)) error {
				served = true
				if readObservationSettings != nil {
					t.Fatal("broker started from JSON unexpectedly exposes observation settings")
				}
				if readRules == nil || updateLimit == nil || createApp == nil || editApp == nil || deleteApp == nil {
					t.Fatal("SQLite broker did not provide the rule handlers")
				}
				got, err := readRules(context.Background())
				if err != nil || !reflect.DeepEqual(got, profiles) {
					t.Fatalf("broker rules = %+v, error = %v, want the imported profiles", got, err)
				}
				initial, err := managedapps.NewRegistry(got)
				if err != nil {
					t.Fatal(err)
				}
				before, err := control.NewActiveChildRules(initial, nil).ChildRules(child)
				if err != nil {
					t.Fatal(err)
				}
				updated, err := updateLimit(context.Background(), control.AppLimitUpdate{
					ChildID: child, AppID: "writer", LimitMinutes: 20, ExpectedRevision: before.Revision,
				})
				if err != nil || updated.Revision == "" || updated.Revision == before.Revision {
					t.Fatalf("update = %+v, error = %v, want updated rules with a new revision", updated, err)
				}
				latest, err := readRules(context.Background())
				if err != nil || len(latest) != 1 || len(latest[0].Apps) != 1 ||
					latest[0].Apps[0].Policy == nil || latest[0].Apps[0].Policy.AppLimit == nil ||
					latest[0].Apps[0].Policy.AppLimit.Limit != 20*time.Minute {
					t.Fatalf("broker rules after update = %+v, error = %v, want the twenty-minute limit", latest, err)
				}
				stored, err := sqlite.ReadRuleProfiles(rulesPath)
				if err != nil || !reflect.DeepEqual(latest, stored) {
					t.Fatalf("stored rules = %+v, error = %v, want the same profiles as read_rules", stored, err)
				}
				granted, err := build(map[string][]string{child: {"writer"}}, map[string]string{child: updated.Revision})
				if err != nil || !bytes.Contains(granted, []byte(writer)) {
					t.Errorf("granted policy = %q, error = %v, want the stored writer path", granted, err)
				}
				revoked, err := build(map[string][]string{child: {}}, map[string]string{child: updated.Revision})
				if err != nil || bytes.Contains(revoked, []byte(writer)) {
					t.Errorf("revoked policy = %q, error = %v, want the baseline only", revoked, err)
				}
				const calculator = `C:\School\calculator.exe`
				created, err := createApp(context.Background(), control.ChildAppRuleCreate{
					ChildID: child, ExpectedRevision: updated.Revision,
					App: control.AppRuleInput{ID: "calculator", ExecutablePaths: []string{calculator}},
				})
				if err != nil || created.Revision == "" || created.Revision == updated.Revision {
					t.Fatalf("create = %+v, error = %v, want rules with a new revision", created, err)
				}
				policyWithoutGrant, err := build(map[string][]string{child: {"writer"}}, map[string]string{child: created.Revision})
				if err != nil || !bytes.Equal(policyWithoutGrant, granted) {
					t.Fatalf("policy after create without the new grant = %q, error = %v, want only the writer grant", policyWithoutGrant, err)
				}
				policyWithGrant, err := build(map[string][]string{child: {"writer", "calculator"}}, map[string]string{child: created.Revision})
				if err != nil || !bytes.Contains(policyWithGrant, []byte(writer)) ||
					!bytes.Contains(policyWithGrant, []byte(calculator)) {
					t.Fatalf("policy with the new grant = %q, error = %v, want both registered paths", policyWithGrant, err)
				}
				const replacement = `C:\School\calculator-new.exe`
				edit := control.ChildAppRuleEdit{
					ChildID: child, ExpectedRevision: created.Revision,
					App: control.AppRuleInput{ID: "calculator", ExecutablePaths: []string{replacement}},
				}
				edited, err := editApp(context.Background(), edit)
				if err != nil || edited.Revision == "" || edited.Revision == created.Revision {
					t.Fatalf("edit = %+v, error = %v, want rules with a new revision", edited, err)
				}
				if _, err := editApp(context.Background(), edit); !errors.Is(err, control.ErrChildRulesConflict) {
					t.Fatalf("stale edit error = %v, want revision conflict", err)
				}

				for _, revisions := range []map[string]string{nil, {child: created.Revision}} {
					policy, err := build(map[string][]string{child: {"calculator"}}, revisions)
					if err != nil || !bytes.Equal(policy, revoked) {
						t.Fatalf("policy with revisions %v = %q, error = %v, want baseline only", revisions, policy, err)
					}
				}
				current, err := build(map[string][]string{child: {"writer", "calculator"}}, map[string]string{child: edited.Revision})
				if err != nil || !bytes.Contains(current, []byte(writer)) ||
					!bytes.Contains(current, []byte(replacement)) || bytes.Contains(current, []byte(calculator)) {
					t.Fatalf("policy with the current revision = %q, error = %v, want writer and the replacement path", current, err)
				}
				deleted, err := deleteApp(context.Background(), control.ChildAppRuleDelete{
					ChildID: child, AppID: "calculator", ExpectedRevision: edited.Revision,
				})
				if err != nil || deleted.Revision == "" || deleted.Revision == edited.Revision {
					t.Fatalf("delete = %+v, error = %v, want a new revision", deleted, err)
				}
				late, err := build(map[string][]string{child: {"writer", "calculator"}}, map[string]string{child: edited.Revision})
				if err != nil || !bytes.Equal(late, revoked) {
					t.Fatalf("late grants = %q, error = %v, want baseline only", late, err)
				}
				remaining, err := build(map[string][]string{child: {"writer", "calculator"}}, map[string]string{child: deleted.Revision})
				if err != nil || !bytes.Equal(remaining, granted) {
					t.Fatalf("grants after deletion = %q, error = %v, want only the writer grant", remaining, err)
				}
				signalReady()
				return serveErr
			}, nil, nil)

			if state == "initialized" {
				if !served || !ready || !errors.Is(err, serveErr) {
					t.Fatalf("served = %t, ready = %t, error = %v, want the listener to run", served, ready, err)
				}
			} else if err == nil || served || ready {
				t.Fatalf("served = %t, ready = %t, error = %v, want rejection before serving", served, ready, err)
			}
			if state == "missing file" {
				if _, err := os.Stat(rulesPath); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("missing rule database must remain absent, stat error = %v", err)
				}
			}
		})
	}
}

func TestRunLaunchPolicyBrokerLoadsConfigBeforeServing(t *testing.T) {
	const child = "S-1-5-21-100-200-300-1001"
	const config = `{
		"baseline": ["%WINDIR%\\explorer.exe"],
		"children": [{
			"sid": "S-1-5-21-100-200-300-1001",
			"apps": [{"id": "writer", "executable_paths": ["C:\\School\\writer.exe"]}]
		}]
	}`
	for _, tt := range []struct {
		name        string
		json        string
		wantExeMode string
	}{
		{name: "default audit mode", json: config, wantExeMode: "AuditOnly"},
		{name: "explicit audit mode", json: `{"exe_enforcement_mode":"AuditOnly",` + config[1:], wantExeMode: "AuditOnly"},
		{name: "enabled executable enforcement", json: `{"exe_enforcement_mode":"Enabled",` + config[1:], wantExeMode: "Enabled"},
		{name: "unknown executable enforcement mode", json: `{"exe_enforcement_mode":"Enforced",` + config[1:]},
		{name: "missing file"},
		{name: "malformed JSON", json: "{"},
		{name: "empty baseline", json: `{"baseline":[],"children":[{"sid":"S-1-5-21-100-200-300-1001"}]}`},
		{name: "no children", json: `{"baseline":["%WINDIR%\\explorer.exe"],"children":[]}`},
		{name: "invalid SID", json: strings.Replace(config, child, "not-a-sid", 1)},
		{name: "unsafe baseline", json: strings.Replace(config, "explorer.exe", "*.exe", 1)},
		{name: "invalid app path", json: strings.Replace(config, `C:\\School\\writer.exe`, "writer.exe", 1)},
		{name: "wildcard app path", json: strings.Replace(config, "writer.exe", "*.exe", 1)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			configPath := filepath.Join(t.TempDir(), "broker.json")
			if tt.json != "" {
				if err := os.WriteFile(configPath, []byte(tt.json), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			serveErr := errors.New("test broker stopped")
			served, ready := false, false
			err := runLaunchPolicyBroker(context.Background(), configPath, "", func() {
				ready = true
			}, func(_ context.Context, signalReady func(), build func(map[string][]string, map[string]string) ([]byte, error),
				_ func(context.Context, observationpipe.HelperLossCloseRequest) error,
				_ func(context.Context, observationpipe.HelperRestartRequest) error,
				readRules func(context.Context) ([]managedapps.ChildProfile, error),
				updateLimit func(context.Context, control.AppLimitUpdate) (control.ChildRules, error),
				createApp func(context.Context, control.ChildAppRuleCreate) (control.ChildRules, error),
				editApp func(context.Context, control.ChildAppRuleEdit) (control.ChildRules, error),
				deleteApp func(context.Context, control.ChildAppRuleDelete) (control.ChildRules, error),
				readObservationSettings func(context.Context) (json.RawMessage, error)) error {
				served = true
				if readRules != nil || updateLimit != nil || createApp != nil || editApp != nil || deleteApp != nil || readObservationSettings != nil {
					t.Error("JSON broker unexpectedly provided a rule handler")
				}
				if ready {
					t.Error("broker reported ready before entering the listener")
				}
				if tt.wantExeMode == "" {
					return serveErr
				}
				data, err := build(map[string][]string{child: {"writer"}}, nil)
				if err != nil || !strings.Contains(string(data), `C:\School\writer.exe`) {
					t.Errorf("registered writer produced %q, error = %v", data, err)
				}
				var policy struct {
					Collections []struct {
						Type string `xml:"Type,attr"`
						Mode string `xml:"EnforcementMode,attr"`
					} `xml:"RuleCollection"`
				}
				if err := xml.Unmarshal(data, &policy); err != nil {
					t.Errorf("decode candidate policy: %v", err)
				}
				modes := make(map[string]string)
				for _, collection := range policy.Collections {
					modes[collection.Type] = collection.Mode
				}
				if len(policy.Collections) != 2 || modes["Exe"] != tt.wantExeMode || modes["Appx"] != "AuditOnly" {
					t.Errorf("collection modes = %v, want Exe %s and Appx AuditOnly", modes, tt.wantExeMode)
				}
				initial := data
				var messages bytes.Buffer
				originalLogger := log.Writer()
				log.SetOutput(&messages)
				t.Cleanup(func() { log.SetOutput(originalLogger) })

				mixed, err := build(map[string][]string{child: {"writer", "unregistered"}}, nil)
				if err != nil || !bytes.Equal(mixed, initial) {
					t.Errorf("mixed grant list = %q, error = %v, want the registered writer grant only", mixed, err)
				}
				baselineOnly, err := build(map[string][]string{child: {}}, nil)
				if err != nil || bytes.Contains(baselineOnly, []byte(`C:\School\writer.exe`)) {
					t.Fatalf("baseline-only policy = %q, error = %v", baselineOnly, err)
				}
				revoked, err := build(map[string][]string{child: {"unregistered"}}, nil)
				if err != nil || !bytes.Equal(revoked, baselineOnly) {
					t.Errorf("updated grants = %q, error = %v, want no app grants after writer expires", revoked, err)
				}
				if !strings.Contains(messages.String(), "unregistered") || !strings.Contains(messages.String(), child) {
					t.Errorf("broker log = %q, want the unknown app ID and its child SID", messages.String())
				}
				for _, grants := range []map[string][]string{
					{},
					{child: {"writer"}, "S-1-5-21-100-200-300-1002": {"writer"}},
				} {
					if policy, err := build(grants, nil); err == nil || len(policy) != 0 {
						t.Errorf("grants %v produced policy %q, error = %v, want rejection", grants, policy, err)
					}
				}
				signalReady()
				return serveErr
			}, nil, nil)
			if tt.wantExeMode != "" {
				if !served || !ready || !errors.Is(err, serveErr) {
					t.Fatalf("served = %t, ready = %t, error = %v, want the listener to signal readiness and return its error", served, ready, err)
				}
			} else if err == nil || served || ready {
				t.Fatalf("served = %t, ready = %t, error = %v, want configuration rejected before serving", served, ready, err)
			}
		})
	}
}
