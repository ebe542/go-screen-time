package observationservice

import (
	"context"
	"crypto/sha256"
	"fmt"
	"time"
)

type launchPolicyUpdater struct {
	build      func(time.Time) ([]byte, error)
	apply      func(context.Context, []byte) error
	lastHash   [sha256.Size]byte
	hasApplied bool
}

func newLaunchPolicyUpdater(
	build func(time.Time) ([]byte, error),
	apply func(context.Context, []byte) error,
) *launchPolicyUpdater {
	return &launchPolicyUpdater{build: build, apply: apply}
}

// Update builds and applies the policy synchronously during startup.
func (u *launchPolicyUpdater) Update(ctx context.Context, at time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	data, err := u.buildPolicy(at)
	if err != nil {
		return err
	}
	return u.applyPolicy(ctx, data)
}

func (u *launchPolicyUpdater) buildPolicy(at time.Time) ([]byte, error) {
	data, err := u.build(at)
	if err != nil {
		return nil, fmt.Errorf("build launch policy: %w", err)
	}
	return data, nil
}

func (u *launchPolicyUpdater) applyPolicy(ctx context.Context, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	hash := sha256.Sum256(data)
	if u.hasApplied && hash == u.lastHash {
		return nil
	}

	if err := u.apply(ctx, data); err != nil {
		u.hasApplied = false
		return fmt.Errorf("apply launch policy: %w", err)
	}

	u.lastHash = hash
	u.hasApplied = true
	return nil
}
