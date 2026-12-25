package observationpipe

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"golang.org/x/sys/windows"

	"github.com/ebe542/go-screen-time/internal/control"
	"github.com/ebe542/go-screen-time/internal/managedapps"
)

type launchPolicyProbeRequest struct {
	Operation string `json:"operation"`
}

type launchPolicyProbeReply struct {
	OK bool `json:"ok"`
}

type launchPolicyAppLimitUpdate struct {
	ChildID          string `json:"child_id"`
	AppID            string `json:"app_id"`
	LimitMinutes     int64  `json:"limit_minutes"`
	ExpectedRevision string `json:"expected_revision"`
}

type launchPolicyAppLimitReply struct {
	Status string              `json:"status"`
	Rules  *control.ChildRules `json:"rules,omitempty"`
}

type launchPolicyAppRuleCreate struct {
	ChildID          string               `json:"child_id"`
	ExpectedRevision string               `json:"expected_revision"`
	App              control.AppRuleInput `json:"app"`
}

type launchPolicyAppRuleDelete struct {
	ChildID          string `json:"child_id"`
	AppID            string `json:"app_id"`
	ExpectedRevision string `json:"expected_revision"`
}

type launchPolicyGrantsRequest struct {
	Operation string                      `json:"operation"`
	Grants    map[string][]string         `json:"grants"`
	Revisions map[string]string           `json:"revisions,omitempty"`
	Close     *HelperLossCloseRequest     `json:"close,omitempty"`
	Restart   *HelperRestartRequest       `json:"restart,omitempty"`
	Update    *launchPolicyAppLimitUpdate `json:"update,omitempty"`
	Create    *launchPolicyAppRuleCreate  `json:"create,omitempty"`
	Edit      *launchPolicyAppRuleCreate  `json:"edit,omitempty"`
	Delete    *launchPolicyAppRuleDelete  `json:"delete,omitempty"`
}

// HelperLossCloseRequest identifies the session and apps for a close attempt.
type HelperLossCloseRequest struct {
	ChildSID  string   `json:"child_sid"`
	SessionID string   `json:"session_id"`
	AppIDs    []string `json:"app_ids"`
}

// HelperRestartRequest identifies the child session that needs a monitoring helper.
type HelperRestartRequest struct {
	ChildSID  string `json:"child_sid"`
	SessionID string `json:"session_id"`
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
	return r.serveLaunchPolicyOperation(ctx, readAuthenticated, apply, false, nil, nil)
}

func (r *Receiver) serveLaunchPolicyImportRequest(
	ctx context.Context,
	readAuthenticated func(context.Context) ([]byte, error),
	apply func(context.Context, map[string][]string) error,
) error {
	return r.serveLaunchPolicyOperation(ctx, readAuthenticated, apply, true, nil, nil)
}

func (r *Receiver) serveLaunchPolicyOperation(
	ctx context.Context,
	readAuthenticated func(context.Context) ([]byte, error),
	apply func(context.Context, map[string][]string) error,
	reportApplyError bool,
	closeApps func(context.Context, HelperLossCloseRequest) error,
	restartHelper func(context.Context, HelperRestartRequest) error,
) error {
	return r.serveLaunchPolicyOperationWithRules(
		ctx, readAuthenticated, withLaunchGrantRevisions(apply), reportApplyError, closeApps, restartHelper, nil, nil, nil, nil, nil, nil,
	)
}

func withLaunchGrantRevisions(apply func(context.Context, map[string][]string) error) func(context.Context, map[string][]string, map[string]string) error {
	if apply == nil {
		return nil
	}
	return func(ctx context.Context, grants map[string][]string, _ map[string]string) error {
		return apply(ctx, grants)
	}
}

func (r *Receiver) serveLaunchPolicyOperationWithRules(
	ctx context.Context,
	readAuthenticated func(context.Context) ([]byte, error),
	apply func(context.Context, map[string][]string, map[string]string) error,
	reportApplyError bool,
	closeApps func(context.Context, HelperLossCloseRequest) error,
	restartHelper func(context.Context, HelperRestartRequest) error,
	readRules func(context.Context) ([]managedapps.ChildProfile, error),
	updateAppLimit func(context.Context, control.AppLimitUpdate) (control.ChildRules, error),
	createApp func(context.Context, control.ChildAppRuleCreate) (control.ChildRules, error),
	editApp func(context.Context, control.ChildAppRuleEdit) (control.ChildRules, error),
	deleteApp func(context.Context, control.ChildAppRuleDelete) (control.ChildRules, error),
	readObservationSettings func(context.Context) (json.RawMessage, error),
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

	if request.Operation == "read_rules" {
		if readRules == nil {
			return errors.New("launch policy rules handler is unavailable")
		}

		rulesCtx, cancelRules := context.WithTimeout(ctx, 5*time.Second)
		profiles, err := readRules(rulesCtx)
		cancelRules()

		replyCtx, cancelReply := context.WithTimeout(ctx, 5*time.Second)
		defer cancelReply()

		reply := struct {
			OK       bool                       `json:"ok"`
			Profiles []managedapps.ChildProfile `json:"profiles,omitempty"`
		}{
			OK: err == nil,
		}
		if err == nil {
			reply.Profiles = profiles
		}

		return errors.Join(err, writeFrame(replyCtx, r.conn, reply))
	}

	if request.Operation == "read_observation_settings" {
		reply := struct {
			OK       bool            `json:"ok"`
			Settings json.RawMessage `json:"settings,omitempty"`
		}{}

		var readErr error
		if readObservationSettings == nil {
			readErr = errors.New("broker observation settings are unavailable")
		} else {
			settingsCtx, cancelSettings := context.WithTimeout(ctx, 5*time.Second)
			settings, err := readObservationSettings(settingsCtx)
			cancelSettings()
			readErr = err
			if err == nil {
				reply.OK = true
				reply.Settings = settings
			}
		}

		replyCtx, cancelReply := context.WithTimeout(ctx, 5*time.Second)
		defer cancelReply()
		return errors.Join(readErr, writeFrame(replyCtx, r.conn, reply))
	}

	switch request.Operation {
	case "update_app_limit":
		var write func(context.Context) (control.ChildRules, error)
		if updateAppLimit != nil && request.Update != nil {
			write = func(ctx context.Context) (control.ChildRules, error) {
				return updateAppLimit(ctx, control.AppLimitUpdate(*request.Update))
			}
		}
		return r.serveLaunchPolicyRuleWrite(ctx, write)
	case "create_child_app_rule":
		var write func(context.Context) (control.ChildRules, error)
		if createApp != nil && request.Create != nil {
			write = func(ctx context.Context) (control.ChildRules, error) {
				return createApp(ctx, control.ChildAppRuleCreate(*request.Create))
			}
		}
		return r.serveLaunchPolicyRuleWrite(ctx, write)
	case "edit_child_app_rule":
		var write func(context.Context) (control.ChildRules, error)
		if editApp != nil && request.Edit != nil {
			write = func(ctx context.Context) (control.ChildRules, error) {
				return editApp(ctx, control.ChildAppRuleEdit(*request.Edit))
			}
		}
		return r.serveLaunchPolicyRuleWrite(ctx, write)
	case "delete_child_app_rule":
		var write func(context.Context) (control.ChildRules, error)
		if deleteApp != nil && request.Delete != nil {
			write = func(ctx context.Context) (control.ChildRules, error) {
				return deleteApp(ctx, control.ChildAppRuleDelete(*request.Delete))
			}
		}
		return r.serveLaunchPolicyRuleWrite(ctx, write)
	}

	var applyErr error
	switch request.Operation {
	case "probe":
	case "build_grants":
		if apply == nil {
			return errors.New("launch policy grant handler is unavailable")
		}

		applyCtx, cancelApply := context.WithTimeout(ctx, time.Minute)
		applyErr = apply(applyCtx, request.Grants, request.Revisions)
		cancelApply()
	case "close_after_helper_loss":
		if closeApps == nil || request.Close == nil {
			return errors.New("launch policy close handler or request is unavailable")
		}

		closeCtx, cancelClose := context.WithTimeout(ctx, 10*time.Second)
		applyErr = closeApps(closeCtx, *request.Close)
		cancelClose()
	case "restart_helper":
		if restartHelper == nil || request.Restart == nil {
			return errors.New("launch policy restart handler or request is unavailable")
		}

		restartCtx, cancelRestart := context.WithTimeout(ctx, 10*time.Second)
		applyErr = restartHelper(restartCtx, *request.Restart)
		cancelRestart()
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

func (r *Receiver) serveLaunchPolicyRuleWrite(
	ctx context.Context,
	write func(context.Context) (control.ChildRules, error),
) error {
	reply := launchPolicyAppLimitReply{Status: "rules_unavailable"}
	if write != nil {
		writeCtx, cancelWrite := context.WithTimeout(ctx, 5*time.Second)
		rules, err := write(writeCtx)
		cancelWrite()
		switch {
		case err == nil:
			reply.Status = "ok"
			reply.Rules = &rules
		case errors.Is(err, control.ErrChildRulesConflict):
			reply.Status = "rules_conflict"
		case errors.Is(err, control.ErrChildRulesNotFound):
			reply.Status = "child_not_found"
		}
	}
	replyCtx, cancelReply := context.WithTimeout(ctx, 5*time.Second)
	defer cancelReply()
	return writeFrame(replyCtx, r.conn, reply)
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
	return s.sendLaunchPolicyGrants(ctx, grants, nil, verifyServer)
}

func (s *Sender) sendLaunchPolicyGrants(
	ctx context.Context,
	grants map[string][]string,
	revisions map[string]string,
	verifyServer func() error,
) error {
	if err := verifyServer(); err != nil {
		return fmt.Errorf("verify launch policy server: %w", err)
	}

	request := launchPolicyGrantsRequest{
		Operation: "build_grants",
		Grants:    grants,
		Revisions: revisions,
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
	return s.BuildVersionedLaunchPolicyGrants(ctx, grants, nil)
}

// BuildVersionedLaunchPolicyGrants asks the verified broker to apply grants for the supplied child revisions.
func (s *Sender) BuildVersionedLaunchPolicyGrants(ctx context.Context, grants map[string][]string, revisions map[string]string) error {
	return s.sendLaunchPolicyGrants(ctx, grants, revisions, func() error {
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
	return s.sendHelperAction(ctx, launchPolicyGrantsRequest{
		Operation: "close_after_helper_loss",
		Close:     &request,
	}, "helper-loss close", verifyServer)
}

// SendHelperRestart requests a monitoring helper from the verified broker.
func (s *Sender) SendHelperRestart(ctx context.Context, request HelperRestartRequest) error {
	return s.sendHelperRestart(ctx, request, func() error {
		return verifyServiceServer(s.ServerPID, func() (uint32, bool, error) {
			return queryNamedServiceStatus(LaunchPolicyServiceName)
		})
	})
}

func (s *Sender) sendHelperRestart(
	ctx context.Context,
	request HelperRestartRequest,
	verifyServer func() error,
) error {
	return s.sendHelperAction(ctx, launchPolicyGrantsRequest{
		Operation: "restart_helper",
		Restart:   &request,
	}, "helper restart", verifyServer)
}

// SendLaunchPolicyAppLimitUpdate sends an app limit update to the verified broker.
func (s *Sender) SendLaunchPolicyAppLimitUpdate(
	ctx context.Context,
	update control.AppLimitUpdate,
) (control.ChildRules, error) {
	return s.sendLaunchPolicyAppLimitUpdate(ctx, update, func() error {
		return verifyServiceServer(s.ServerPID, func() (uint32, bool, error) {
			return queryNamedServiceStatus(LaunchPolicyServiceName)
		})
	})
}

// SendLaunchPolicyCreateAppRule sends a new app rule to the verified broker.
func (s *Sender) SendLaunchPolicyCreateAppRule(
	ctx context.Context,
	create control.ChildAppRuleCreate,
) (control.ChildRules, error) {
	return s.sendLaunchPolicyCreateAppRule(ctx, create, func() error {
		return verifyServiceServer(s.ServerPID, func() (uint32, bool, error) {
			return queryNamedServiceStatus(LaunchPolicyServiceName)
		})
	})
}

func (s *Sender) sendLaunchPolicyCreateAppRule(
	ctx context.Context,
	create control.ChildAppRuleCreate,
	verifyServer func() error,
) (control.ChildRules, error) {
	if err := verifyServer(); err != nil {
		return control.ChildRules{}, fmt.Errorf("verify launch policy broker: %w", err)
	}

	wireCreate := launchPolicyAppRuleCreate(create)
	request := launchPolicyGrantsRequest{
		Operation: "create_child_app_rule",
		Create:    &wireCreate,
	}
	if err := writeFrame(ctx, s.conn, request); err != nil {
		return control.ChildRules{}, fmt.Errorf("write app rule creation request: %w", err)
	}
	return s.readLaunchPolicyRuleWriteReply(ctx, create.ChildID)
}

// SendLaunchPolicyEditAppRule sends an edited app rule to the verified broker.
func (s *Sender) SendLaunchPolicyEditAppRule(
	ctx context.Context,
	edit control.ChildAppRuleEdit,
) (control.ChildRules, error) {
	return s.sendLaunchPolicyEditAppRule(ctx, edit, func() error {
		return verifyServiceServer(s.ServerPID, func() (uint32, bool, error) {
			return queryNamedServiceStatus(LaunchPolicyServiceName)
		})
	})
}

func (s *Sender) sendLaunchPolicyEditAppRule(
	ctx context.Context,
	edit control.ChildAppRuleEdit,
	verifyServer func() error,
) (control.ChildRules, error) {
	if err := verifyServer(); err != nil {
		return control.ChildRules{}, fmt.Errorf("verify launch policy broker: %w", err)
	}
	wireEdit := launchPolicyAppRuleCreate(edit)
	request := launchPolicyGrantsRequest{
		Operation: "edit_child_app_rule",
		Edit:      &wireEdit,
	}
	if err := writeFrame(ctx, s.conn, request); err != nil {
		return control.ChildRules{}, fmt.Errorf("write app rule edit request: %w", err)
	}
	return s.readLaunchPolicyRuleWriteReply(ctx, edit.ChildID)
}

// SendLaunchPolicyDeleteAppRule requests deletion of an app rule from the verified broker.
func (s *Sender) SendLaunchPolicyDeleteAppRule(
	ctx context.Context,
	request control.ChildAppRuleDelete,
) (control.ChildRules, error) {
	return s.sendLaunchPolicyDeleteAppRule(ctx, request, func() error {
		return verifyServiceServer(s.ServerPID, func() (uint32, bool, error) {
			return queryNamedServiceStatus(LaunchPolicyServiceName)
		})
	})
}

func (s *Sender) sendLaunchPolicyDeleteAppRule(
	ctx context.Context,
	request control.ChildAppRuleDelete,
	verifyServer func() error,
) (control.ChildRules, error) {
	if err := verifyServer(); err != nil {
		return control.ChildRules{}, fmt.Errorf("verify launch policy broker: %w", err)
	}
	wireDelete := launchPolicyAppRuleDelete(request)
	frame := launchPolicyGrantsRequest{
		Operation: "delete_child_app_rule",
		Delete:    &wireDelete,
	}
	if err := writeFrame(ctx, s.conn, frame); err != nil {
		return control.ChildRules{}, fmt.Errorf("write app rule deletion request: %w", err)
	}
	return s.readLaunchPolicyRuleWriteReply(ctx, request.ChildID)
}

func (s *Sender) sendLaunchPolicyAppLimitUpdate(
	ctx context.Context,
	update control.AppLimitUpdate,
	verifyServer func() error,
) (control.ChildRules, error) {
	if err := verifyServer(); err != nil {
		return control.ChildRules{}, fmt.Errorf("verify launch policy broker: %w", err)
	}

	wireUpdate := launchPolicyAppLimitUpdate(update)
	request := launchPolicyGrantsRequest{
		Operation: "update_app_limit",
		Update:    &wireUpdate,
	}
	if err := writeFrame(ctx, s.conn, request); err != nil {
		return control.ChildRules{}, fmt.Errorf("write app limit update: %w", err)
	}

	return s.readLaunchPolicyRuleWriteReply(ctx, update.ChildID)
}

func (s *Sender) readLaunchPolicyRuleWriteReply(ctx context.Context, childID string) (control.ChildRules, error) {
	payload, err := readFrame(ctx, s.conn)
	if err != nil {
		return control.ChildRules{}, fmt.Errorf("read rule update reply: %w", err)
	}
	var reply launchPolicyAppLimitReply
	if err := json.Unmarshal(payload, &reply); err != nil {
		return control.ChildRules{}, fmt.Errorf("decode rule update reply: %w", err)
	}

	switch reply.Status {
	case "ok":
		if reply.Rules == nil || reply.Rules.ChildID != childID || reply.Rules.Revision == "" {
			return control.ChildRules{}, errors.New("broker returned invalid updated child rules")
		}
		return *reply.Rules, nil
	case "rules_conflict":
		return control.ChildRules{}, control.ErrChildRulesConflict
	case "child_not_found":
		return control.ChildRules{}, control.ErrChildRulesNotFound
	case "rules_unavailable":
		return control.ChildRules{}, errors.New("broker rule update unavailable")
	default:
		return control.ChildRules{}, fmt.Errorf("unexpected rule update status %q", reply.Status)
	}
}

// ReadLaunchPolicyObservationSettings reads settings from the verified broker.
func (s *Sender) ReadLaunchPolicyObservationSettings(ctx context.Context) (json.RawMessage, error) {
	return s.readLaunchPolicyObservationSettings(ctx, func() error {
		return verifyServiceServer(s.ServerPID, func() (uint32, bool, error) {
			return queryNamedServiceStatus(LaunchPolicyServiceName)
		})
	})
}

func (s *Sender) readLaunchPolicyObservationSettings(
	ctx context.Context,
	verifyServer func() error,
) (json.RawMessage, error) {
	if err := verifyServer(); err != nil {
		return nil, fmt.Errorf("verify launch policy broker: %w", err)
	}
	request := launchPolicyProbeRequest{Operation: "read_observation_settings"}
	if err := writeFrame(ctx, s.conn, request); err != nil {
		return nil, fmt.Errorf("write observation settings request: %w", err)
	}
	payload, err := readFrame(ctx, s.conn)
	if err != nil {
		return nil, fmt.Errorf("read observation settings reply: %w", err)
	}
	var reply struct {
		OK       bool            `json:"ok"`
		Settings json.RawMessage `json:"settings"`
	}
	if err := json.Unmarshal(payload, &reply); err != nil {
		return nil, fmt.Errorf("decode observation settings reply: %w", err)
	}
	if !reply.OK {
		return nil, errors.New("broker rejected the observation settings request")
	}
	if !bytes.HasPrefix(bytes.TrimSpace(reply.Settings), []byte("{")) {
		return nil, errors.New("broker returned invalid observation settings")
	}
	return reply.Settings, nil
}

// ReadLaunchPolicyRules retrieves the imported profiles from the verified broker.
func (s *Sender) ReadLaunchPolicyRules(ctx context.Context) ([]managedapps.ChildProfile, error) {
	return s.readLaunchPolicyRules(ctx, func() error {
		return verifyServiceServer(s.ServerPID, func() (uint32, bool, error) {
			return queryNamedServiceStatus(LaunchPolicyServiceName)
		})
	})
}

func (s *Sender) readLaunchPolicyRules(
	ctx context.Context,
	verifyServer func() error,
) ([]managedapps.ChildProfile, error) {
	if err := verifyServer(); err != nil {
		return nil, fmt.Errorf("verify launch policy broker: %w", err)
	}

	request := launchPolicyProbeRequest{Operation: "read_rules"}
	if err := writeFrame(ctx, s.conn, request); err != nil {
		return nil, fmt.Errorf("write rules request: %w", err)
	}

	payload, err := readFrame(ctx, s.conn)
	if err != nil {
		return nil, fmt.Errorf("read rules reply: %w", err)
	}

	var reply struct {
		OK       *bool                      `json:"ok"`
		Profiles []managedapps.ChildProfile `json:"profiles"`
	}
	if err := json.Unmarshal(payload, &reply); err != nil {
		return nil, fmt.Errorf("decode rules reply: %w", err)
	}
	if reply.OK == nil {
		return nil, errors.New("rules reply is missing ok")
	}
	if !*reply.OK {
		return nil, errors.New("broker rejected the rules request")
	}
	if len(reply.Profiles) == 0 {
		return nil, errors.New("broker returned an empty rules snapshot")
	}
	return reply.Profiles, nil
}

func (s *Sender) sendHelperAction(
	ctx context.Context,
	frame launchPolicyGrantsRequest,
	description string,
	verifyServer func() error,
) error {
	if err := verifyServer(); err != nil {
		return fmt.Errorf("verify launch policy broker: %w", err)
	}
	if err := writeFrame(ctx, s.conn, frame); err != nil {
		return fmt.Errorf("write %s request: %w", description, err)
	}

	payload, err := readFrame(ctx, s.conn)
	if err != nil {
		return fmt.Errorf("read %s reply: %w", description, err)
	}
	var reply struct {
		OK *bool `json:"ok"`
	}
	if err := json.Unmarshal(payload, &reply); err != nil {
		return fmt.Errorf("decode %s reply: %w", description, err)
	}
	if reply.OK == nil {
		return fmt.Errorf("%s reply is missing ok", description)
	}
	if !*reply.OK {
		return fmt.Errorf("broker rejected the %s request", description)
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
	apply func(context.Context, map[string][]string, map[string]string) error,
	closeApps func(context.Context, HelperLossCloseRequest) error,
	restartHelper func(context.Context, HelperRestartRequest) error,
	readRules func(context.Context) ([]managedapps.ChildProfile, error),
	updateLimit func(context.Context, control.AppLimitUpdate) (control.ChildRules, error),
	createApp func(context.Context, control.ChildAppRuleCreate) (control.ChildRules, error),
	editApp func(context.Context, control.ChildAppRuleEdit) (control.ChildRules, error),
	deleteApp func(context.Context, control.ChildAppRuleDelete) (control.ChildRules, error),
	readObservationSettings func(context.Context) (json.RawMessage, error),
	report func(error),
) error {
	if serviceSID == nil {
		return errors.New("launch policy server requires a service SID")
	}
	return serveLaunchPolicyImportsWithRulesReader(
		ctx, listener,
		func(ctx context.Context, receiver *Receiver) ([]byte, error) {
			return receiver.readLaunchPolicyFrame(ctx, serviceSID)
		},
		apply, closeApps, restartHelper, readRules, updateLimit, createApp, editApp, deleteApp, readObservationSettings, report,
	)
}

func serveLaunchPolicyImportsWithReader(
	ctx context.Context,
	listener *Listener,
	readAuthenticated func(context.Context, *Receiver) ([]byte, error),
	apply func(context.Context, map[string][]string) error,
	closeApps func(context.Context, HelperLossCloseRequest) error,
	restartHelper func(context.Context, HelperRestartRequest) error,
	report func(error),
) error {
	return serveLaunchPolicyImportsWithRulesReader(
		ctx, listener, readAuthenticated, withLaunchGrantRevisions(apply), closeApps, restartHelper, nil, nil, nil, nil, nil, nil, report,
	)
}

func serveLaunchPolicyImportsWithRulesReader(
	ctx context.Context,
	listener *Listener,
	readAuthenticated func(context.Context, *Receiver) ([]byte, error),
	apply func(context.Context, map[string][]string, map[string]string) error,
	closeApps func(context.Context, HelperLossCloseRequest) error,
	restartHelper func(context.Context, HelperRestartRequest) error,
	readRules func(context.Context) ([]managedapps.ChildProfile, error),
	updateLimit func(context.Context, control.AppLimitUpdate) (control.ChildRules, error),
	createApp func(context.Context, control.ChildAppRuleCreate) (control.ChildRules, error),
	editApp func(context.Context, control.ChildAppRuleEdit) (control.ChildRules, error),
	deleteApp func(context.Context, control.ChildAppRuleDelete) (control.ChildRules, error),
	readObservationSettings func(context.Context) (json.RawMessage, error),
	report func(error),
) error {
	runCtx, cancel := context.WithCancel(ctx)
	var workers sync.WaitGroup
	defer func() {
		cancel()
		workers.Wait()
	}()

	var applySerially func(context.Context, map[string][]string, map[string]string) error
	if apply != nil {
		importSlot := make(chan struct{}, 1)
		applySerially = func(ctx context.Context, grants map[string][]string, revisions map[string]string) error {
			select {
			case importSlot <- struct{}{}:
				defer func() { <-importSlot }()
			case <-ctx.Done():
				return ctx.Err()
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			return apply(ctx, grants, revisions)
		}
	}

	var reportMu sync.Mutex
	for {
		receiver, err := listener.Accept(runCtx)
		if err != nil {
			if runCtx.Err() != nil {
				return runCtx.Err()
			}
			return fmt.Errorf("accept launch policy request: %w", err)
		}

		workers.Go(func() {
			err := receiver.serveLaunchPolicyOperationWithRules(
				runCtx,
				func(ctx context.Context) ([]byte, error) {
					return readAuthenticated(ctx, receiver)
				},
				applySerially, true, closeApps, restartHelper, readRules, updateLimit, createApp, editApp, deleteApp, readObservationSettings,
			)
			_ = receiver.Close()
			if err != nil && report != nil {
				reportMu.Lock()
				report(err)
				reportMu.Unlock()
			}
		})
	}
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
