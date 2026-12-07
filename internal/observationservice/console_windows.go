package observationservice

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"sync"
	"time"

	"golang.org/x/sys/windows"

	"github.com/ebe542/go-screen-time/internal/control"
	"github.com/ebe542/go-screen-time/internal/managedapps"
	"github.com/ebe542/go-screen-time/internal/observationpipe"
	"github.com/ebe542/go-screen-time/internal/storage/sqlite"
)

const maximumObservationGap = 15 * time.Second

// RunWithReadiness starts the configured pipes and reports when they are open.
func RunWithReadiness(
	ctx context.Context,
	configPath, dbPath, pipeName string,
	location *time.Location,
	report func(Report),
	ready func(),
) error {
	return RunWithParentPipe(ctx, configPath, dbPath, pipeName, pipeName+"-parent",
		location, report, ready)
}

func RunWithParentPipe(
	ctx context.Context,
	configPath, dbPath, pipeName, parentPipeName string,
	location *time.Location,
	report func(Report),
	ready func(),
) error {
	config, err := os.Open(configPath)
	if err != nil {
		return fmt.Errorf("open child profiles: %w", err)
	}
	settings, loadErr := decodeServiceConfig(config)
	closeErr := config.Close()
	if loadErr != nil {
		return fmt.Errorf("load child profiles: %w", loadErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close child profiles: %w", closeErr)
	}

	registry, parentLogin, err := buildServiceConfig(settings)
	if err != nil {
		return fmt.Errorf("load child profiles: %w", err)
	}

	store, err := sqlite.Open(dbPath, location)
	if err != nil {
		return fmt.Errorf("open usage ledger: %w", err)
	}
	defer store.Close()

	storedApps, err := store.AppRules()
	if err != nil {
		return fmt.Errorf("load saved app rules: %w", err)
	}
	registry, err = control.LoadStoredChildAppRules(registry, storedApps)
	if err != nil {
		return fmt.Errorf("apply saved app rules: %w", err)
	}

	overrides, err := store.AppLimitOverrides()
	if err != nil {
		return fmt.Errorf("load saved app limits: %w", err)
	}
	activeRules, err := control.NewActiveChildRulesWithOverrides(
		registry, overrides, store.SaveAppLimitOverride, store.DeleteAppLimitOverride,
		storedApps...,
	)
	if err != nil {
		return fmt.Errorf("apply saved app limits: %w", err)
	}
	controller, err := control.NewControllerWithActiveRules(activeRules, store, maximumObservationGap)
	if err != nil {
		return fmt.Errorf("start access controller: %w", err)
	}

	var redeem func(observationpipe.PeerIdentity, []byte, time.Time) error
	if settings.Bonus != nil {
		pcKey, trustedParents, err := loadBonusKeys(*settings.Bonus, configPath)
		if err != nil {
			return err
		}
		redeem = newBonusRedemptionHandler(store, activeRules, settings.Bonus.PCID, pcKey, trustedParents)
	}

	listener, err := observationpipe.Listen(pipeName)
	if err != nil {
		return fmt.Errorf("listen for session helpers: %w", err)
	}
	defer listener.Close()

	if err := ctx.Err(); err != nil {
		return err
	}
	var parentListener *observationpipe.Listener
	if parentLogin != nil {
		parentListener, err = observationpipe.ListenParent(parentPipeName, parentLogin.AllowedSIDs())
		if err != nil {
			return fmt.Errorf("listen for parent connections: %w", err)
		}
		defer parentListener.Close()
	}
	if ready != nil {
		ready()
	}
	intake := control.NewObservationIntake(controller)
	if parentListener == nil {
		return ServeWithBonusRedemption(ctx, listener, intake, activeConsoleSession, time.Now, report, redeem)
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	done := make(chan error, 2)
	go func() {
		done <- ServeWithBonusRedemption(runCtx, listener, intake, activeConsoleSession, time.Now, report, redeem)
	}()
	reports := control.NewParentUsageReports(location, store.DailyUsage, store.WeeklyUsage).
		WithChildProfiles(func(sid string) (managedapps.ChildProfile, bool) {
			return activeRules.Registry().Profile(sid)
		}).
		WithAppLimitUpdates(activeRules.UpdateAppLimit).
		WithAppLimitResets(activeRules.ResetAppLimit).
		WithChildAppRuleCreation(
			func(request control.ChildAppRuleCreate) (control.ChildRules, error) {
				return activeRules.CreateChildAppRule(request, store.InsertAppRule)
			}).
		WithChildAppRuleDeletion(func(request control.ChildAppRuleDelete) (control.ChildRules, error) {
			return activeRules.DeleteChildAppRule(request, store.DeleteAppRule)
		}).
		WithChildAppRuleEditing(func(request control.ChildAppRuleEdit) (control.ChildRules, error) {
			return activeRules.EditChildAppRule(request, store.UpdateAppRule)
		}).
		WithBonusGrants(store.GrantBonus)
	go func() {
		done <- serveParentPipe(runCtx, parentListener, parentLogin, reports)
	}()

	err = <-done
	cancel()
	<-done
	return err
}

// RunConsole loads the child profiles and starts the local observation service.
func RunConsole(
	ctx context.Context,
	configPath, dbPath, pipeName string,
	location *time.Location,
	report func(Report),
) error {
	return RunWithReadiness(ctx, configPath, dbPath, pipeName, location, report, nil)
}

func activeConsoleSession() (string, error) {
	sessionID := windows.WTSGetActiveConsoleSessionId()
	if sessionID == 0xffffffff {
		return "", nil
	}
	return strconv.FormatUint(uint64(sessionID), 10), nil
}

func serveParentPipe(
	ctx context.Context,
	listener *observationpipe.Listener,
	login *control.ParentLogin,
	reports control.ParentUsageReports,
) error {
	runCtx, cancel := context.WithCancel(ctx)
	var workers sync.WaitGroup
	defer func() {
		cancel()
		workers.Wait()
	}()

	const maxConnections = 8
	slots := make(chan struct{}, maxConnections)
	for {
		select {
		case slots <- struct{}{}:
		case <-runCtx.Done():
			return runCtx.Err()
		}

		receiver, err := listener.Accept(runCtx)
		if err != nil {
			<-slots
			if runCtx.Err() != nil {
				return runCtx.Err()
			}
			return fmt.Errorf("accept parent connection: %w", err)
		}

		workers.Go(func() {
			defer func() { <-slots }()
			defer receiver.Close()

			sessionCtx, endSession := context.WithTimeout(runCtx, 5*time.Minute)
			defer endSession()
			_ = receiver.ServeParentWithReports(sessionCtx, login, reports, time.Now)
		})
	}
}
