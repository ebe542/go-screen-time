// Command sessionhelper reports foreground observations for its Windows session.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"log"
	"os"
	"os/signal"
	"time"

	"github.com/ebe542/go-screen-time/internal/observationpipe"
	"github.com/ebe542/go-screen-time/internal/sessionobserver"
	"github.com/ebe542/go-screen-time/internal/tracking"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "close-after-helper-loss":
			return runHelperLossCloseCommand(
				os.Args[2:],
				sessionobserver.CurrentWindowsSessionIdentity,
				sessionobserver.ListVisibleWindowProcesses,
				func(window sessionobserver.ForegroundProcess) error {
					return requestHelperLossWindowClose(
						window,
						sessionobserver.InspectWindowProcess,
						sessionobserver.RequestWindowClose,
					)
				},
			)
		case "redeem-bonus", "redeem-bonus-dialog":
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
			defer stop()

			dial := func(ctx context.Context, name string) (bonusPipeClient, error) {
				return observationpipe.Dial(ctx, name)
			}
			if os.Args[1] == "redeem-bonus-dialog" {
				return runRedeemBonusWithDialog(ctx, os.Args[2:], dial, showBonusDialog)
			}
			return runRedeemBonus(ctx, os.Args[2:], os.Stdout, dial)
		}
	}

	dbPath := flag.String("record-db", "", "SQLite file for the foreground usage test")
	timedPath := flag.String("timed-exe", "", "full path of the time-limited test executable")
	unrestrictedPath := flag.String("unrestricted-exe", "", "full path of the unrestricted test executable")
	pipeName := flag.String("pipe", "", "send observations to a local service pipe")
	headless := flag.Bool("headless", false, "omit observation output on stdout")
	flag.Parse()

	if *pipeName != "" && (*dbPath != "" || *timedPath != "" || *unrestrictedPath != "") {
		return errors.New("-pipe cannot be combined with recording options")
	}

	var diagnostic *usageDiagnostic
	if *dbPath != "" || *timedPath != "" || *unrestrictedPath != "" {
		var err error
		diagnostic, err = newUsageDiagnostic(*dbPath, *timedPath, *unrestrictedPath, time.Local)
		if err != nil {
			return err
		}
		defer diagnostic.Close()
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	if *pipeName != "" {
		if err := observationpipe.ValidateLocalPipeName(*pipeName); err != nil {
			return err
		}
		if err := setupInstalledToastShortcut(*pipeName); err != nil {
			log.Printf("set up toast shortcut: %v", err)
		}
	}

	output := json.NewEncoder(os.Stdout)
	monitor := func(ctx context.Context, sender *observationpipe.Sender) (bool, error) {
		closeTracker := newBlockedCloseTracker(10 * time.Second)
		retry := false
		err := sessionobserver.RunWindowsMonitorWithTarget(ctx, func(
			observation tracking.Observation,
			target sessionobserver.WindowTarget,
			readErr error,
		) error {
			if readErr != nil {
				log.Printf("foreground observation: %v", readErr)
			}

			if sender != nil {
				exchangeCtx, cancelExchange := context.WithTimeout(ctx, 5*time.Second)
				defer cancelExchange()

				if err := sender.Send(exchangeCtx, observation); err != nil {
					retry = true
					return err
				}
				decision, err := sender.ReadDecision(exchangeCtx)
				if err != nil {
					retry = true
					return err
				}
				if err := closeTracker.closeBlockedWindow(
					decision.Access,
					target,
					time.Now(),
					sender.VerifyGoScreenTimeService,
					func() (sessionobserver.WindowTarget, error) {
						current, err := (sessionobserver.WindowsForegroundSource{}).ForegroundProcess()
						return current.Target, err
					},
					sessionobserver.InspectWindowForClose,
					sessionobserver.WindowStillBelongsToProcess,
					sessionobserver.RequestWindowClose,
				); err != nil {
					log.Printf("request close for blocked window: %v", err)
				}
				if err := notifyAdvanceWarning(
					decision.Warning,
					observation.ExecutablePath,
					func() error {
						return sender.VerifyGoScreenTimeService()
					},
					func(appName string, remaining time.Duration) error {
						log.Printf("advance warning: %s in %s", decision.Warning.Reason, remaining)
						return showWarningToast(ctx, appName, remaining)
					},
				); err != nil {
					log.Printf("advance warning notification: %v", err)
				}
				return nil
			}

			line := struct {
				tracking.Observation
				Status     string `json:"status"`
				MediaUsage string `json:"media_usage,omitempty"`
			}{
				Observation: observation,
				Status:      statusName(observation.State),
			}

			if diagnostic != nil {
				used, err := diagnostic.Observe(observation)
				if err != nil {
					return err
				}
				line.MediaUsage = used.String()
			}
			if *headless {
				return nil
			}
			return output.Encode(line)
		})
		return retry, err
	}

	var err error
	if *pipeName == "" {
		_, err = monitor(ctx, nil)
	} else {
		err = runObservationPipe(ctx, 2*time.Second, func(ctx context.Context) (*observationpipe.Sender, error) {
			dialCtx, cancelDial := context.WithTimeout(ctx, 5*time.Second)
			defer cancelDial()
			return observationpipe.Dial(dialCtx, *pipeName)
		}, monitor)
	}
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

func runObservationPipe[Sender interface{ Close() error }](
	ctx context.Context,
	retryDelay time.Duration,
	dial func(context.Context) (Sender, error),
	monitor func(context.Context, Sender) (retry bool, err error),
) error {
	return runObservationReconnectLoop(ctx, retryDelay, func(ctx context.Context) (bool, error) {
		sender, err := dial(ctx)
		if err != nil {
			return true, err
		}
		defer sender.Close()

		return monitor(ctx, sender)
	})
}

func runObservationReconnectLoop(
	ctx context.Context,
	retryDelay time.Duration,
	runConnection func(context.Context) (retry bool, err error),
) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		retry, err := runConnection(ctx)
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if !retry {
			return err
		}
		if err != nil {
			log.Printf("observation connection: %v", err)
		}

		timer := time.NewTimer(retryDelay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func statusName(state tracking.ObservationState) string {
	switch state {
	case tracking.ObservationForeground:
		return "foreground"
	case tracking.ObservationInactive:
		return "inactive"
	default:
		return "unavailable"
	}
}
