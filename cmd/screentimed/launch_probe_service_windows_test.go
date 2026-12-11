package main

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/ebe542/go-screen-time/internal/observationpipe"
)

func TestLaunchGrantSmokeClientReadiness(t *testing.T) {
	const child = "S-1-5-21-100-200-300-1001"
	transportErr := errors.New("test pipe unavailable")
	rejected := observationpipe.ErrLaunchPolicyGrantsRejected

	for _, tt := range []struct {
		name    string
		results []error
		ready   bool
		wantErr error
	}{
		{name: "accepted then explicitly rejected", results: []error{nil, rejected}, ready: true, wantErr: context.Canceled},
		{name: "valid request rejected", results: []error{rejected}, wantErr: rejected},
		{name: "transport failure on valid request", results: []error{transportErr}, wantErr: transportErr},
		{name: "transport failure on invalid request", results: []error{nil, transportErr}, wantErr: transportErr},
		{name: "invalid request accepted", results: []error{nil, nil}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var sent []map[string][]string
			_, handler, err := launchProbeServiceHandler("client", func(ctx context.Context) error {
				return checkLaunchGrantSmoke(ctx, child, func(_ context.Context, grants map[string][]string) error {
					call := len(sent)
					sent = append(sent, grants)
					if call >= len(tt.results) {
						return errors.New("unexpected extra request")
					}
					return tt.results[call]
				})
			}, nil)
			if err != nil {
				t.Fatal(err)
			}
			ready := false
			err = handler.run(ctx, func() {
				ready = true
				cancel()
			})
			if ready != tt.ready || err == nil || (tt.wantErr != nil && !errors.Is(err, tt.wantErr)) {
				t.Fatalf("ready = %t, error = %v, want ready = %t and error matching %v", ready, err, tt.ready, tt.wantErr)
			}
			want := []map[string][]string{
				{child: {"winver"}},
				{child: {"go-screen-time-smoke-unregistered"}},
			}
			if !reflect.DeepEqual(sent, want[:len(tt.results)]) {
				t.Errorf("sent %v, want %v", sent, want[:len(tt.results)])
			}
		})
	}
}

func TestLaunchRevokeSmokeClientReadiness(t *testing.T) {
	const child = "S-1-5-21-100-200-300-1001"
	for _, tt := range []struct {
		name    string
		sendErr error
	}{
		{name: "accepted"},
		{name: "rejected", sendErr: observationpipe.ErrLaunchPolicyGrantsRejected},
		{name: "transport failure", sendErr: errors.New("test pipe unavailable")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			calls := 0
			_, handler, err := launchProbeServiceHandler("client", func(ctx context.Context) error {
				return checkLaunchRevokeSmoke(ctx, child, func(_ context.Context, grants map[string][]string) error {
					calls++
					want := map[string][]string{child: {}}
					if !reflect.DeepEqual(grants, want) {
						t.Errorf("sent %v, want an explicit empty grant list for %s", grants, child)
					}
					return tt.sendErr
				})
			}, nil)
			if err != nil {
				t.Fatal(err)
			}
			ready := false
			err = handler.run(ctx, func() {
				ready = true
				cancel()
			})
			wantReady := tt.sendErr == nil
			wantErr := tt.sendErr
			if wantReady {
				wantErr = context.Canceled
			}
			if calls != 1 || ready != wantReady || !errors.Is(err, wantErr) {
				t.Errorf("calls = %d, ready = %t, error = %v, want 1 call, ready = %t and error matching %v",
					calls, ready, err, wantReady, wantErr)
			}
		})
	}
}

func TestLaunchProbeServiceMode(t *testing.T) {
	denied := errors.New("test probe denied")
	for _, tt := range []struct {
		mode    string
		name    string
		probe   error
		called  string
		ready   bool
		wantErr error
	}{
		{"server", "GoScreenTimePolicy", nil, "serve", true, context.Canceled},
		{"client", "GoScreenTime", nil, "probe", true, context.Canceled},
		{"other-client", "GoScreenTimePolicyProbeDenied", denied, "probe", false, denied},
	} {
		t.Run(tt.mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var called string
			name, handler, err := launchProbeServiceHandler(tt.mode,
				func(context.Context) error {
					called = "probe"
					return tt.probe
				},
				func(ctx context.Context, ready func()) error {
					called = "serve"
					ready()
					return ctx.Err()
				},
			)
			if err != nil || name != tt.name {
				t.Fatalf("mode = (%s, %v), want service %s", name, err, tt.name)
			}
			ready := false
			err = handler.run(ctx, func() {
				ready = true
				cancel()
			})
			if called != tt.called || ready != tt.ready || !errors.Is(err, tt.wantErr) {
				t.Errorf("called %q, ready %t, error %v, want %q, %t, %v", called, ready, err, tt.called, tt.ready, tt.wantErr)
			}
		})
	}
	if _, _, err := launchProbeServiceHandler("unknown", nil, nil); err == nil {
		t.Error("an unknown launch probe mode was accepted")
	}
}
