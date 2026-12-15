package observationpipe

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"golang.org/x/sys/windows"
)

type launchPolicyProbeRequest struct {
	Operation string `json:"operation"`
}

type launchPolicyProbeReply struct {
	OK bool `json:"ok"`
}

type launchPolicyGrantsRequest struct {
	Operation string                  `json:"operation"`
	Grants    map[string][]string     `json:"grants"`
	Close     *HelperLossCloseRequest `json:"close,omitempty"`
}

// HelperLossCloseRequest identifies the session and apps for a close attempt.
type HelperLossCloseRequest struct {
	ChildSID  string   `json:"child_sid"`
	SessionID string   `json:"session_id"`
	AppIDs    []string `json:"app_ids"`
}

// ErrLaunchPolicyGrantsRejected indicates that the broker rejected a grant request.
var ErrLaunchPolicyGrantsRejected = errors.New("launch policy grants were not accepted")

func (r *Receiver) serveLaunchPolicyRequest(
	ctx context.Context,
	readAuthenticated func(context.Context) ([]byte, error),
	buildCandidate func(map[string][]string) ([]byte, error),
) error {
	var apply func(context.Context, map[string][]string) error
	if buildCandidate != nil {
		apply = func(_ context.Context, grants map[string][]string) error {
			_, err := buildCandidate(grants)
			return err
		}
	}
	return r.serveLaunchPolicyOperation(ctx, readAuthenticated, apply, false, nil)
}

func (r *Receiver) serveLaunchPolicyImportRequest(
	ctx context.Context,
	readAuthenticated func(context.Context) ([]byte, error),
	apply func(context.Context, map[string][]string) error,
) error {
	return r.serveLaunchPolicyOperation(ctx, readAuthenticated, apply, true, nil)
}

func (r *Receiver) serveLaunchPolicyOperation(
	ctx context.Context,
	readAuthenticated func(context.Context) ([]byte, error),
	apply func(context.Context, map[string][]string) error,
	reportApplyError bool,
	closeApps func(context.Context, HelperLossCloseRequest) error,
) error {
	readCtx, cancelRead := context.WithTimeout(ctx, 5*time.Second)
	payload, err := readAuthenticated(readCtx)
	cancelRead()
	if err != nil {
		return err
	}

	var request launchPolicyGrantsRequest
	if err := json.Unmarshal(payload, &request); err != nil {
		return fmt.Errorf("decode launch policy request: %w", err)
	}

	var applyErr error
	switch request.Operation {
	case "probe":
	case "build_grants":
		if apply == nil {
			return errors.New("launch policy grant handler is unavailable")
		}

		applyCtx, cancelApply := context.WithTimeout(ctx, time.Minute)
		applyErr = apply(applyCtx, request.Grants)
		cancelApply()
	case "close_after_helper_loss":
		if closeApps == nil || request.Close == nil {
			return errors.New("launch policy close handler or request is unavailable")
		}

		closeCtx, cancelClose := context.WithTimeout(ctx, 10*time.Second)
		applyErr = closeApps(closeCtx, *request.Close)
		cancelClose()
	default:
		return errors.New("unsupported launch policy operation")
	}

	replyCtx, cancelReply := context.WithTimeout(ctx, 5*time.Second)
	defer cancelReply()
	replyErr := writeFrame(replyCtx, r.conn, launchPolicyProbeReply{OK: applyErr == nil})
	if reportApplyError {
		return errors.Join(applyErr, replyErr)
	}
	return replyErr
}

func (r *Receiver) serveLaunchPolicyProbe(
	ctx context.Context,
	readAuthenticated func(context.Context) ([]byte, error),
) error {
	payload, err := readAuthenticated(ctx)
	if err != nil {
		return err
	}

	var request launchPolicyProbeRequest
	if err := json.Unmarshal(payload, &request); err != nil {
		return fmt.Errorf("decode launch policy probe: %w", err)
	}
	if request.Operation != "probe" {
		return errors.New("unsupported launch policy operation")
	}

	return writeFrame(ctx, r.conn, launchPolicyProbeReply{OK: true})
}

const LaunchPolicyServiceName = "GoScreenTimePolicy"

// ServeLaunchPolicyProbe answers a probe after verifying the client's service SID.
func (r *Receiver) ServeLaunchPolicyProbe(ctx context.Context, serviceSID *windows.SID) error {
	return r.serveLaunchPolicyProbe(ctx, func(ctx context.Context) ([]byte, error) {
		return r.readLaunchPolicyFrame(ctx, serviceSID)
	})
}

// ProbeLaunchPolicy verifies the registered import service before sending a probe.
func (s *Sender) ProbeLaunchPolicy(ctx context.Context) error {
	return s.probeLaunchPolicy(ctx, func() error {
		return verifyServiceServer(s.ServerPID, func() (uint32, bool, error) {
			return queryNamedServiceStatus(LaunchPolicyServiceName)
		})
	})
}

func (s *Sender) probeLaunchPolicy(ctx context.Context, verifyServer func() error) error {
	if err := verifyServer(); err != nil {
		return fmt.Errorf("verify launch policy server: %w", err)
	}
	if err := writeFrame(ctx, s.conn, launchPolicyProbeRequest{Operation: "probe"}); err != nil {
		return fmt.Errorf("send launch policy probe: %w", err)
	}

	payload, err := readFrame(ctx, s.conn)
	if err != nil {
		return fmt.Errorf("read launch policy probe reply: %w", err)
	}
	var reply launchPolicyProbeReply
	if err := json.Unmarshal(payload, &reply); err != nil {
		return fmt.Errorf("decode launch policy probe reply: %w", err)
	}
	if !reply.OK {
		return errors.New("launch policy probe was not acknowledged")
	}
	return nil
}

func (s *Sender) buildLaunchPolicyGrants(
	ctx context.Context,
	grants map[string][]string,
	verifyServer func() error,
) error {
	if err := verifyServer(); err != nil {
		return fmt.Errorf("verify launch policy server: %w", err)
	}

	request := launchPolicyGrantsRequest{
		Operation: "build_grants",
		Grants:    grants,
	}
	if err := writeFrame(ctx, s.conn, request); err != nil {
		return fmt.Errorf("send launch policy grants: %w", err)
	}

	payload, err := readFrame(ctx, s.conn)
	if err != nil {
		return fmt.Errorf("read launch policy grants reply: %w", err)
	}

	var reply launchPolicyProbeReply
	if err := json.Unmarshal(payload, &reply); err != nil {
		return fmt.Errorf("decode launch policy grants reply: %w", err)
	}
	if !reply.OK {
		return ErrLaunchPolicyGrantsRejected
	}
	return nil
}

// BuildLaunchPolicyGrants asks the verified broker to build a policy candidate.
func (s *Sender) BuildLaunchPolicyGrants(ctx context.Context, grants map[string][]string) error {
	return s.buildLaunchPolicyGrants(ctx, grants, func() error {
		return verifyServiceServer(s.ServerPID, func() (uint32, bool, error) {
			return queryNamedServiceStatus(LaunchPolicyServiceName)
		})
	})
}

// SendHelperLossClose sends a close request to the verified launch policy broker.
func (s *Sender) SendHelperLossClose(ctx context.Context, request HelperLossCloseRequest) error {
	return s.sendHelperLossClose(ctx, request, func() error {
		return verifyServiceServer(s.ServerPID, func() (uint32, bool, error) {
			return queryNamedServiceStatus(LaunchPolicyServiceName)
		})
	})
}

func (s *Sender) sendHelperLossClose(
	ctx context.Context,
	request HelperLossCloseRequest,
	verifyServer func() error,
) error {
	if err := verifyServer(); err != nil {
		return fmt.Errorf("verify launch policy broker: %w", err)
	}

	frame := launchPolicyGrantsRequest{
		Operation: "close_after_helper_loss",
		Close:     &request,
	}
	if err := writeFrame(ctx, s.conn, frame); err != nil {
		return fmt.Errorf("write helper-loss close request: %w", err)
	}

	payload, err := readFrame(ctx, s.conn)
	if err != nil {
		return fmt.Errorf("read helper-loss close reply: %w", err)
	}

	var reply struct {
		OK *bool `json:"ok"`
	}
	if err := json.Unmarshal(payload, &reply); err != nil {
		return fmt.Errorf("decode helper-loss close reply: %w", err)
	}
	if reply.OK == nil {
		return errors.New("helper-loss close reply is missing ok")
	}
	if !*reply.OK {
		return errors.New("broker rejected the helper-loss close request")
	}
	return nil
}

// ListenLaunchPolicy creates a pipe restricted to the enrolled service SID.
func ListenLaunchPolicy(name, serviceSID string) (*Listener, error) {
	security, err := launchPolicyPipeSecurity(serviceSID)
	if err != nil {
		return nil, err
	}
	return listenWithSecurity(name, security)
}

// ServeLaunchPolicyProbes handles one authenticated probe per connection.
func ServeLaunchPolicyProbes(
	ctx context.Context,
	listener *Listener,
	serviceSID *windows.SID,
	report func(error),
) error {
	return ServeLaunchPolicyRequests(ctx, listener, serviceSID, nil, report)
}

// ServeLaunchPolicyRequests handles one authenticated request per connection.
func ServeLaunchPolicyRequests(
	ctx context.Context,
	listener *Listener,
	serviceSID *windows.SID,
	buildCandidate func(map[string][]string) ([]byte, error),
	report func(error),
) error {
	return serveLaunchPolicyConnections(ctx, listener, serviceSID, report,
		func(receiver *Receiver, readAuthenticated func(context.Context) ([]byte, error)) error {
			return receiver.serveLaunchPolicyRequest(ctx, readAuthenticated, buildCandidate)
		},
	)
}

// ServeLaunchPolicyImports handles authenticated grants and applies the policy.
func ServeLaunchPolicyImports(
	ctx context.Context,
	listener *Listener,
	serviceSID *windows.SID,
	apply func(context.Context, map[string][]string) error,
	closeApps func(context.Context, HelperLossCloseRequest) error,
	report func(error),
) error {
	return serveLaunchPolicyConnections(ctx, listener, serviceSID, report,
		func(receiver *Receiver, readAuthenticated func(context.Context) ([]byte, error)) error {
			return receiver.serveLaunchPolicyOperation(ctx, readAuthenticated, apply, true, closeApps)
		},
	)
}

func serveLaunchPolicyConnections(
	ctx context.Context,
	listener *Listener,
	serviceSID *windows.SID,
	report func(error),
	handle func(*Receiver, func(context.Context) ([]byte, error)) error,
) error {
	if serviceSID == nil {
		return errors.New("launch policy server requires a service SID")
	}

	for {
		receiver, err := listener.Accept(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("accept launch policy request: %w", err)
		}

		err = handle(receiver, func(requestCtx context.Context) ([]byte, error) {
			return receiver.readLaunchPolicyFrame(requestCtx, serviceSID)
		})
		_ = receiver.Close()

		if err != nil && report != nil {
			report(err)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
}
