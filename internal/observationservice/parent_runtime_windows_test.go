package observationservice

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ebe542/go-screen-time/internal/control"
	"github.com/ebe542/go-screen-time/internal/observationpipe"
)

func TestRunWithParentPipeLifecycle(t *testing.T) {
	verifier, err := control.HashParentPassword("test parent password")
	if err != nil {
		t.Fatal(err)
	}
	sid, _ := testWindowsIdentity(t)
	withParents := fmt.Sprintf(`{"children":[],"parents":{"allowed_sids":[%q],"password_verifier":%q}}`, sid, verifier)
	for _, tt := range []struct {
		name    string
		config  string
		parents bool
	}{
		{name: "without parents", config: `{"children":[]}`},
		{name: "with parents", config: withParents, parents: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			configPath, dbPath, pipeName, parentPipeName := parentRuntimePaths(t, tt.config)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			ready := make(chan struct{})
			done := make(chan error, 1)
			go func() {
				done <- RunWithParentPipe(ctx, configPath, dbPath, pipeName, parentPipeName,
					time.UTC, nil, func() { close(ready) })
			}()
			select {
			case <-ready:
			case err := <-done:
				t.Fatalf("service stopped before readiness: %v", err)
			case <-ctx.Done():
				t.Fatalf("wait for readiness: %v", ctx.Err())
			}

			observation, err := observationpipe.Dial(ctx, pipeName)
			if err != nil {
				t.Fatalf("dial observation pipe: %v", err)
			}
			defer observation.Close()
			var parent *observationpipe.Sender
			if tt.parents {
				parent, err = observationpipe.Dial(ctx, parentPipeName)
				if err != nil {
					t.Fatalf("dial parent pipe: %v", err)
				}
				defer parent.Close()
			} else {
				unused, err := observationpipe.Listen(parentPipeName)
				if err != nil {
					t.Fatalf("parent pipe name occupied without parent settings: %v", err)
				}
				_ = unused.Close()
			}

			cancel()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Errorf("service stopped with %v, want context.Canceled", err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("service did not stop after cancellation")
			}
			if parent != nil {
				readCtx, stop := context.WithTimeout(context.Background(), time.Second)
				defer stop()
				if _, err := parent.ReadDecision(readCtx); err == nil || errors.Is(err, context.DeadlineExceeded) {
					t.Errorf("parent pipe read after service stop = %v, want a closed connection", err)
				}
			}
		})
	}
}

func TestRunWithParentPipeDoesNotReportReadyWhenParentListenFails(t *testing.T) {
	verifier, err := control.HashParentPassword("test parent password")
	if err != nil {
		t.Fatal(err)
	}
	sid, _ := testWindowsIdentity(t)
	config := fmt.Sprintf(`{"children":[],"parents":{"allowed_sids":[%q],"password_verifier":%q}}`, sid, verifier)
	configPath, dbPath, pipeName, _ := parentRuntimePaths(t, config)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ready := false
	err = RunWithParentPipe(ctx, configPath, dbPath, pipeName, "invalid-pipe-name",
		time.UTC, nil, func() { ready = true })
	if ready || err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("ready = %t, error = %v, want parent pipe startup failure", ready, err)
	}
	listener, err := observationpipe.Listen(pipeName)
	if err != nil {
		t.Fatalf("observation pipe was not released after startup failure: %v", err)
	}
	_ = listener.Close()
}

func parentRuntimePaths(t *testing.T, config string) (string, string, string, string) {
	t.Helper()
	dir := t.TempDir()
	configPath := filepath.Join(dir, "profiles.json")
	if err := os.WriteFile(configPath, []byte(config), 0600); err != nil {
		t.Fatalf("write profiles: %v", err)
	}
	pipeName := fmt.Sprintf(`\\.\pipe\go-screen-time-runtime-test-%d-%d`, os.Getpid(), time.Now().UnixNano())
	return configPath, filepath.Join(dir, "usage.db"), pipeName, pipeName + "-parent"
}
