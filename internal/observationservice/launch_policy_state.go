package observationservice

import (
	"context"
	"errors"
	"fmt"
)

type launchPolicyRecord struct {
	Confirmed string `json:"confirmed"`
	Pending   string `json:"pending,omitempty"`
}

type launchPolicyState struct {
	backend launchPolicyBackend
	record  launchPolicyRecord
	save    func(launchPolicyRecord) error
	blocked bool
}

func newLaunchPolicyState(
	ctx context.Context,
	backend launchPolicyBackend,
	record launchPolicyRecord,
	save func(launchPolicyRecord) error,
) (*launchPolicyState, error) {
	const emptyPolicy = `<AppLockerPolicy Version="1"/>`

	needsSave := record.Confirmed == "" || record.Pending != ""
	if record.Confirmed == "" {
		if record.Pending != "" {
			return nil, errors.New("pending launch policy has no confirmed predecessor")
		}
		record.Confirmed = emptyPolicy
	}

	local, err := backend.ReadLocal(ctx)
	if err != nil {
		return nil, fmt.Errorf("read local launch policy at startup: %w", err)
	}
	effective, err := backend.ReadEffective(ctx)
	if err != nil {
		return nil, fmt.Errorf("read effective launch policy at startup: %w", err)
	}
	localKey, err := launchPolicyKey(local)
	if err != nil {
		return nil, fmt.Errorf("decode local launch policy at startup: %w", err)
	}
	effectiveKey, err := launchPolicyKey(effective)
	if err != nil {
		return nil, fmt.Errorf("decode effective launch policy at startup: %w", err)
	}
	if localKey != effectiveKey {
		return nil, errors.New("local and effective launch policies differ at startup")
	}

	confirmedKey, err := launchPolicyKey([]byte(record.Confirmed))
	if err != nil {
		return nil, fmt.Errorf("decode confirmed launch policy: %w", err)
	}
	var pendingKey string
	if record.Pending != "" {
		pendingKey, err = launchPolicyKey([]byte(record.Pending))
		if err != nil {
			return nil, fmt.Errorf("decode pending launch policy: %w", err)
		}
	}
	switch {
	case localKey == confirmedKey:
	case record.Pending != "" && localKey == pendingKey:
		record.Confirmed = record.Pending
	default:
		return nil, errors.New("Windows launch policy does not match the saved state")
	}

	record.Pending = ""
	if needsSave {
		if err := save(record); err != nil {
			return nil, fmt.Errorf("save verified startup launch policy: %w", err)
		}
	}
	return &launchPolicyState{backend: backend, record: record, save: save}, nil
}

func (s *launchPolicyState) apply(ctx context.Context, candidate []byte) error {
	if s.blocked {
		return errors.New("launch policy imports are blocked until the saved state is verified")
	}
	if _, err := launchPolicyKey(candidate); err != nil {
		return fmt.Errorf("decode launch policy candidate: %w", err)
	}

	pending := launchPolicyRecord{
		Confirmed: s.record.Confirmed,
		Pending:   string(candidate),
	}
	if err := s.save(pending); err != nil {
		return fmt.Errorf("save pending launch policy: %w", err)
	}

	if err := installLaunchPolicy(ctx, s.backend, []byte(s.record.Confirmed), candidate); err != nil {
		if errors.Is(err, errLaunchPolicyRestoreFailed) {
			s.blocked = true
			return err
		}
		if saveErr := s.save(s.record); saveErr != nil {
			s.blocked = true
			return errors.Join(err, fmt.Errorf("clear pending launch policy: %w", saveErr))
		}
		return err
	}

	confirmed := launchPolicyRecord{Confirmed: string(candidate)}
	if err := s.save(confirmed); err != nil {
		s.blocked = true
		return fmt.Errorf("save confirmed launch policy: %w", err)
	}
	s.record = confirmed
	return nil
}
