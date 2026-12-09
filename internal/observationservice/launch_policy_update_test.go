package observationservice

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

func TestLaunchPolicyUpdaterAppliesChangesAndRetriesFailures(t *testing.T) {
	ctx := context.Background()
	start := time.Date(2026, time.December, 8, 15, 0, 0, 0, time.UTC)
	buildFailure := errors.New("build policy failed")
	applyFailure := errors.New("apply policy failed")
	const allowed = `<AppLockerPolicy access="allowed"/>`
	const blocked = `<AppLockerPolicy access="blocked"/>`
	var policy string
	var buildErr, applyErr error
	var builtAt time.Time
	var applyCalls []string

	updater := newLaunchPolicyUpdater(
		func(at time.Time) ([]byte, error) {
			builtAt = at
			return []byte(policy), buildErr
		},
		func(_ context.Context, data []byte) error {
			applyCalls = append(applyCalls, string(data))
			return applyErr
		},
	)

	for i, step := range []struct {
		name     string
		policy   string
		buildErr error
		applyErr error
		want     []string
	}{
		{name: "first policy", policy: allowed, want: []string{allowed}},
		{name: "unchanged policy", policy: allowed},
		{name: "budget expires", policy: blocked, want: []string{blocked}},
		{name: "build fails", policy: allowed, buildErr: buildFailure},
		{name: "bonus changes policy but apply fails", policy: allowed, applyErr: applyFailure, want: []string{allowed}},
		{name: "retry bonus policy", policy: allowed, want: []string{allowed}},
		{name: "successful retry is remembered", policy: allowed},
	} {
		t.Run(step.name, func(t *testing.T) {
			policy, buildErr, applyErr = step.policy, step.buildErr, step.applyErr
			applyCalls = nil
			at := start.Add(time.Duration(i) * time.Second)
			err := updater.Update(ctx, at)
			wantErr := step.buildErr
			if wantErr == nil {
				wantErr = step.applyErr
			}
			if !errors.Is(err, wantErr) {
				t.Errorf("update error = %v, want %v", err, wantErr)
			}
			if !builtAt.Equal(at) {
				t.Errorf("policy built for %v, want %v", builtAt, at)
			}
			if !slices.Equal(applyCalls, step.want) {
				t.Errorf("applied policies = %v, want %v", applyCalls, step.want)
			}
		})
	}
}
