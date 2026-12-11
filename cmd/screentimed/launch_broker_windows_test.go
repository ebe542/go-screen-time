package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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
		name  string
		json  string
		valid bool
	}{
		{name: "valid config", json: config, valid: true},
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
			err := runLaunchPolicyBroker(context.Background(), configPath, func() {
				ready = true
			}, func(_ context.Context, signalReady func(), build func(map[string][]string) ([]byte, error)) error {
				served = true
				if ready {
					t.Error("broker reported ready before entering the listener")
				}
				if !tt.valid {
					return serveErr
				}
				data, err := build(map[string][]string{child: {"writer"}})
				if err != nil || !strings.Contains(string(data), `C:\School\writer.exe`) {
					t.Errorf("registered writer produced %q, error = %v", data, err)
				}
				data, err = build(map[string][]string{child: {"unregistered"}})
				if err == nil || len(data) != 0 {
					t.Errorf("unregistered app produced %q, error = %v", data, err)
				}
				signalReady()
				return serveErr
			})
			if tt.valid {
				if !served || !ready || !errors.Is(err, serveErr) {
					t.Fatalf("served = %t, ready = %t, error = %v, want the listener to signal readiness and return its error", served, ready, err)
				}
			} else if err == nil || served || ready {
				t.Fatalf("served = %t, ready = %t, error = %v, want configuration rejected before serving", served, ready, err)
			}
		})
	}
}
