package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"time"

	"golang.org/x/sys/windows"

	"github.com/ebe542/go-screen-time/internal/control"
	"github.com/ebe542/go-screen-time/internal/managedapps"
	"github.com/ebe542/go-screen-time/internal/observationpipe"
	"github.com/ebe542/go-screen-time/internal/observationservice"
)

func launchProbeServiceHandler(
	mode string,
	probe func(context.Context) error,
	serve func(context.Context, func()) error,
) (string, serviceHandler, error) {
	if mode == "server" {
		return observationpipe.LaunchPolicyServiceName, serviceHandler{run: serve}, nil
	}

	var name string
	switch mode {
	case "client":
		name = windowsServiceName
	case "other-client":
		name = "GoScreenTimePolicyProbeDenied"
	default:
		return "", serviceHandler{}, fmt.Errorf("unknown launch probe service mode %q", mode)
	}

	return name, serviceHandler{
		run: func(ctx context.Context, ready func()) error {
			if err := probe(ctx); err != nil {
				return err
			}
			ready()
			<-ctx.Done()
			return ctx.Err()
		},
	}, nil
}

const launchPolicyProbePipe = `\\.\pipe\go-screen-time-launch-policy-probe`

func serveLaunchProbe(ctx context.Context, ready func()) error {
	return serveLaunchBrokerRequests(ctx, ready, nil)
}

func serveLaunchBrokerRequests(
	ctx context.Context,
	ready func(),
	buildCandidate func(map[string][]string) ([]byte, error),
) error {
	return serveLaunchBrokerPipe(ready, func(listener *observationpipe.Listener, sid *windows.SID) error {
		return observationpipe.ServeLaunchPolicyRequests(ctx, listener, sid, buildCandidate, logLaunchBrokerError)
	})
}

func serveLaunchBrokerImports(
	ctx context.Context,
	ready func(),
	journalPath string,
	buildCandidate func(map[string][]string, map[string]string) ([]byte, error),
	closeApps func(context.Context, observationpipe.HelperLossCloseRequest) error,
	restartHelper func(context.Context, observationpipe.HelperRestartRequest) error,
	readRules func(context.Context) ([]managedapps.ChildProfile, error),
	updateLimit func(context.Context, control.AppLimitUpdate) (control.ChildRules, error),
	createApp func(context.Context, control.ChildAppRuleCreate) (control.ChildRules, error),
	editApp func(context.Context, control.ChildAppRuleEdit) (control.ChildRules, error),
	deleteApp func(context.Context, control.ChildAppRuleDelete) (control.ChildRules, error),
	readObservationSettings func(context.Context) (json.RawMessage, error),
) error {
	startupCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	apply, err := observationservice.NewWindowsLaunchPolicyGrantHandler(startupCtx, journalPath, buildCandidate)
	cancel()
	if err != nil {
		return err
	}

	return serveLaunchBrokerPipe(ready, func(listener *observationpipe.Listener, sid *windows.SID) error {
		return observationpipe.ServeLaunchPolicyImports(ctx, listener, sid, apply, closeApps, restartHelper,
			readRules, updateLimit, createApp, editApp, deleteApp, readObservationSettings, logLaunchBrokerError)
	})
}

func serveLaunchBrokerPipe(
	ready func(),
	serve func(*observationpipe.Listener, *windows.SID) error,
) error {
	sid, _, _, err := windows.LookupSID("", `NT SERVICE\GoScreenTime`)
	if err != nil {
		return fmt.Errorf("resolve GoScreenTime service SID: %w", err)
	}

	listener, err := observationpipe.ListenLaunchPolicy(launchPolicyProbePipe, sid.String())
	if err != nil {
		return fmt.Errorf("open launch policy pipe: %w", err)
	}
	defer listener.Close()

	ready()
	return serve(listener, sid)
}

func logLaunchBrokerError(err error) {
	log.Printf("launch policy request: %v", err)
}

func sendLaunchProbe(ctx context.Context) error {
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	sender, err := observationpipe.Dial(probeCtx, launchPolicyProbePipe)
	if err != nil {
		return fmt.Errorf("connect to launch policy probe pipe: %w", err)
	}
	defer sender.Close()

	return sender.ProbeLaunchPolicy(probeCtx)
}

func checkLaunchGrantSmoke(
	ctx context.Context,
	childSID string,
	send func(context.Context, map[string][]string) error,
) error {
	if err := send(ctx, map[string][]string{childSID: {"winver"}}); err != nil {
		return fmt.Errorf("submit valid launch grants: %w", err)
	}

	err := send(ctx, map[string][]string{})
	switch {
	case errors.Is(err, observationpipe.ErrLaunchPolicyGrantsRejected):
		return nil
	case err != nil:
		return fmt.Errorf("submit invalid launch grants: %w", err)
	default:
		return errors.New("broker accepted an incomplete smoke-test grant list")
	}
}

func checkLaunchRevokeSmoke(
	ctx context.Context,
	childSID string,
	send func(context.Context, map[string][]string) error,
) error {
	if err := send(ctx, map[string][]string{childSID: {}}); err != nil {
		return fmt.Errorf("submit empty launch grants: %w", err)
	}
	return nil
}

func sendLaunchGrantSmoke(ctx context.Context, childSID string) error {
	return checkLaunchGrantSmoke(ctx, childSID, sendLaunchSmokeGrants)
}

func sendLaunchSmokeGrants(ctx context.Context, grants map[string][]string) error {
	requestCtx, cancel := context.WithTimeout(ctx, 2*time.Minute+15*time.Second)
	defer cancel()

	sender, err := observationpipe.Dial(requestCtx, launchPolicyProbePipe)
	if err != nil {
		return fmt.Errorf("connect to launch policy broker: %w", err)
	}
	defer sender.Close()

	return sender.BuildLaunchPolicyGrants(requestCtx, grants)
}
