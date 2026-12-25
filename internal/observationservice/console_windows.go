package observationservice

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/windows"

	"github.com/ebe542/go-screen-time/internal/control"
	"github.com/ebe542/go-screen-time/internal/managedapps"
	"github.com/ebe542/go-screen-time/internal/observationpipe"
	"github.com/ebe542/go-screen-time/internal/storage/sqlite"
)

const maximumObservationGap = 15 * time.Second

type launchControlOptions struct {
	baseline            []string
	backend             launchPolicyBackend
	interval            time.Duration
	brokerPipe          string
	closeOnHelperLoss   bool
	restartOnHelperLoss bool
	readBrokerRules     func(context.Context) ([]managedapps.ChildProfile, error)
	readBrokerSettings  func(context.Context) (sqlite.ObservationSettings, error)
	updateBrokerLimit   func(context.Context, control.AppLimitUpdate) (control.ChildRules, error)
	createBrokerApp     func(context.Context, control.ChildAppRuleCreate) (control.ChildRules, error)
	editBrokerApp       func(context.Context, control.ChildAppRuleEdit) (control.ChildRules, error)
	deleteBrokerApp     func(context.Context, control.ChildAppRuleDelete) (control.ChildRules, error)
}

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

// RunWithLaunchBroker starts the observation service and publishes launch grants.
func RunWithLaunchBroker(
	ctx context.Context,
	configPath, dbPath, pipeName, brokerPipe string,
	closeOnHelperLoss, restartOnHelperLoss, useBrokerRules bool,
	location *time.Location,
	report func(Report),
	ready func(),
) error {
	launch := &launchControlOptions{
		brokerPipe:          brokerPipe,
		interval:            5 * time.Second,
		closeOnHelperLoss:   closeOnHelperLoss,
		restartOnHelperLoss: restartOnHelperLoss,
	}
	if useBrokerRules {
		if configPath == "" {
			launch.readBrokerSettings = func(ctx context.Context) (sqlite.ObservationSettings, error) {
				dialCtx, cancelDial := context.WithTimeout(ctx, 5*time.Second)
				sender, err := observationpipe.Dial(dialCtx, brokerPipe)
				cancelDial()
				if err != nil {
					return sqlite.ObservationSettings{}, fmt.Errorf("connect to launch policy broker: %w", err)
				}
				defer sender.Close()

				requestCtx, cancelRequest := context.WithTimeout(ctx, 5*time.Second)
				defer cancelRequest()
				data, err := sender.ReadLaunchPolicyObservationSettings(requestCtx)
				if err != nil {
					return sqlite.ObservationSettings{}, err
				}
				var settings sqlite.ObservationSettings
				if err := json.Unmarshal(data, &settings); err != nil {
					return sqlite.ObservationSettings{}, fmt.Errorf("decode broker observation settings: %w", err)
				}
				return settings, nil
			}
		}
		launch.readBrokerRules = func(ctx context.Context) ([]managedapps.ChildProfile, error) {
			dialCtx, cancelDial := context.WithTimeout(ctx, 5*time.Second)
			sender, err := observationpipe.Dial(dialCtx, brokerPipe)
			cancelDial()
			if err != nil {
				return nil, fmt.Errorf("connect to launch policy broker: %w", err)
			}
			defer sender.Close()

			requestCtx, cancelRequest := context.WithTimeout(ctx, 5*time.Second)
			defer cancelRequest()
			return sender.ReadLaunchPolicyRules(requestCtx)
		}
		launch.updateBrokerLimit = func(ctx context.Context, update control.AppLimitUpdate) (control.ChildRules, error) {
			dialCtx, cancelDial := context.WithTimeout(ctx, 5*time.Second)
			sender, err := observationpipe.Dial(dialCtx, brokerPipe)
			cancelDial()
			if err != nil {
				return control.ChildRules{}, fmt.Errorf("connect to launch policy broker: %w", err)
			}
			defer sender.Close()

			requestCtx, cancelRequest := context.WithTimeout(ctx, 10*time.Second)
			defer cancelRequest()
			return sender.SendLaunchPolicyAppLimitUpdate(requestCtx, update)
		}
		launch.createBrokerApp = func(ctx context.Context, request control.ChildAppRuleCreate) (control.ChildRules, error) {
			dialCtx, cancelDial := context.WithTimeout(ctx, 5*time.Second)
			sender, err := observationpipe.Dial(dialCtx, brokerPipe)
			cancelDial()
			if err != nil {
				return control.ChildRules{}, fmt.Errorf("connect to launch policy broker: %w", err)
			}
			defer sender.Close()

			requestCtx, cancelRequest := context.WithTimeout(ctx, 10*time.Second)
			defer cancelRequest()
			return sender.SendLaunchPolicyCreateAppRule(requestCtx, request)
		}
		launch.editBrokerApp = func(ctx context.Context, request control.ChildAppRuleEdit) (control.ChildRules, error) {
			dialCtx, cancelDial := context.WithTimeout(ctx, 5*time.Second)
			sender, err := observationpipe.Dial(dialCtx, brokerPipe)
			cancelDial()
			if err != nil {
				return control.ChildRules{}, fmt.Errorf("connect to launch policy broker: %w", err)
			}
			defer sender.Close()

			requestCtx, cancelRequest := context.WithTimeout(ctx, 10*time.Second)
			defer cancelRequest()
			return sender.SendLaunchPolicyEditAppRule(requestCtx, request)
		}
		launch.deleteBrokerApp = func(ctx context.Context, request control.ChildAppRuleDelete) (control.ChildRules, error) {
			dialCtx, cancelDial := context.WithTimeout(ctx, 5*time.Second)
			sender, err := observationpipe.Dial(dialCtx, brokerPipe)
			cancelDial()
			if err != nil {
				return control.ChildRules{}, fmt.Errorf("connect to launch policy broker: %w", err)
			}
			defer sender.Close()

			requestCtx, cancelRequest := context.WithTimeout(ctx, 10*time.Second)
			defer cancelRequest()
			return sender.SendLaunchPolicyDeleteAppRule(requestCtx, request)
		}
	}
	return runWithParentPipe(
		ctx, configPath, dbPath, pipeName, pipeName+"-parent", location, report, ready,
		launch,
	)
}

func RunWithParentPipe(
	ctx context.Context,
	configPath, dbPath, pipeName, parentPipeName string,
	location *time.Location,
	report func(Report),
	ready func(),
) error {
	return runWithParentPipe(ctx, configPath, dbPath, pipeName, parentPipeName, location, report, ready, nil)
}

func loadActiveChildRules(
	ctx context.Context,
	registry *managedapps.Registry,
	store *sqlite.Ledger,
	readBrokerRules func(context.Context) ([]managedapps.ChildProfile, error),
) (*control.ActiveChildRules, error) {
	if readBrokerRules != nil {
		profiles, err := readBrokerRules(ctx)
		if err != nil {
			return nil, fmt.Errorf("load broker rules: %w", err)
		}
		if len(profiles) == 0 {
			return nil, fmt.Errorf("broker returned no child profiles")
		}

		brokerRegistry, err := managedapps.NewRegistry(profiles)
		if err != nil {
			return nil, fmt.Errorf("validate broker rules: %w", err)
		}
		return control.NewActiveChildRules(brokerRegistry, nil), nil
	}

	storedApps, err := store.AppRules()
	if err != nil {
		return nil, fmt.Errorf("load saved app rules: %w", err)
	}
	registry, err = control.LoadStoredChildAppRules(registry, storedApps)
	if err != nil {
		return nil, fmt.Errorf("apply saved app rules: %w", err)
	}

	overrides, err := store.AppLimitOverrides()
	if err != nil {
		return nil, fmt.Errorf("load saved app limits: %w", err)
	}
	activeRules, err := control.NewActiveChildRulesWithOverrides(
		registry, overrides, store.SaveAppLimitOverride, store.DeleteAppLimitOverride,
		storedApps...,
	)
	if err != nil {
		return nil, fmt.Errorf("apply saved app limits: %w", err)
	}
	return activeRules, nil
}

func newBrokerRuleWriter(
	ctx context.Context,
	activeRules *control.ActiveChildRules,
	read func(context.Context) ([]managedapps.ChildProfile, error),
) func(func(context.Context) (control.ChildRules, error)) (control.ChildRules, error) {
	var mu sync.Mutex

	return func(write func(context.Context) (control.ChildRules, error)) (control.ChildRules, error) {
		mu.Lock()
		defer mu.Unlock()

		if err := ctx.Err(); err != nil {
			return control.ChildRules{}, err
		}

		confirmed, sendErr := write(ctx)
		profiles, readErr := read(ctx)
		if readErr != nil {
			return control.ChildRules{}, errors.Join(sendErr, fmt.Errorf("reload broker rules: %w", readErr))
		}
		if len(profiles) == 0 {
			return control.ChildRules{}, errors.Join(sendErr, errors.New("broker returned no child profiles"))
		}

		registry, err := managedapps.NewRegistry(profiles)
		if err != nil {
			return control.ChildRules{}, errors.Join(sendErr, fmt.Errorf("validate broker rules: %w", err))
		}
		activeRules.ReplaceBrokerRegistry(registry)

		if sendErr != nil {
			return control.ChildRules{}, sendErr
		}
		return confirmed, nil
	}
}

func runWithParentPipe(
	ctx context.Context,
	configPath, dbPath, pipeName, parentPipeName string,
	location *time.Location,
	report func(Report),
	ready func(),
	launch *launchControlOptions,
) error {
	var readBrokerRules func(context.Context) ([]managedapps.ChildProfile, error)
	if launch != nil {
		readBrokerRules = launch.readBrokerRules
	}
	var settings profileConfig
	if configPath != "" {
		config, err := os.Open(configPath)
		if err != nil {
			return fmt.Errorf("open child profiles: %w", err)
		}
		loaded, loadErr := decodeServiceConfig(config)
		closeErr := config.Close()
		if loadErr != nil {
			return fmt.Errorf("load child profiles: %w", loadErr)
		}
		if closeErr != nil {
			return fmt.Errorf("close child profiles: %w", closeErr)
		}
		settings = loaded
	} else {
		if readBrokerRules == nil || launch.readBrokerSettings == nil {
			return errors.New("startup without a profile file requires broker rules and observation settings")
		}
		stored, err := launch.readBrokerSettings(ctx)
		if err != nil {
			return fmt.Errorf("load broker observation settings: %w", err)
		}
		if stored.Parents != nil {
			parents := parentAccessConfig(*stored.Parents)
			settings.Parents = &parents
		}
		if stored.Bonus != nil {
			if !filepath.IsAbs(stored.Bonus.PCPrivateKeyFile) {
				return errors.New("broker bonus private key path must be absolute")
			}
			for i, path := range stored.Bonus.TrustedParentKeyFiles {
				if !filepath.IsAbs(path) {
					return fmt.Errorf("broker bonus trusted parent key path %d must be absolute", i)
				}
			}
			bonus := bonusConfig(*stored.Bonus)
			settings.Bonus = &bonus
		}
	}
	if readBrokerRules != nil {
		settings.Children = nil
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

	activeRules, err := loadActiveChildRules(ctx, registry, store, readBrokerRules)
	if err != nil {
		return err
	}
	if readBrokerRules != nil && parentLogin != nil {
		for _, parentSID := range parentLogin.AllowedSIDs() {
			for _, childSID := range activeRules.Registry().ChildSIDs() {
				if strings.EqualFold(parentSID, childSID) {
					return fmt.Errorf("a child account cannot have parent access")
				}
			}
		}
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

	intake := control.NewObservationIntake(controller)
	var updater *launchPolicyUpdater
	var ticks <-chan time.Time

	if launch != nil && launch.brokerPipe != "" {
		updater = newMonitoredLaunchGrantUpdater(
			intake,
			controller.BuildMonitoredLaunchGrantSnapshot,
			func(ctx context.Context, snapshot control.LaunchGrantSnapshot) error {
				dialCtx, cancelDial := context.WithTimeout(ctx, 5*time.Second)
				sender, err := observationpipe.Dial(dialCtx, launch.brokerPipe)
				cancelDial()
				if err != nil {
					return fmt.Errorf("connect to launch policy broker: %w", err)
				}
				defer sender.Close()

				requestCtx, cancelRequest := context.WithTimeout(ctx, 2*time.Minute+15*time.Second)
				defer cancelRequest()
				return sender.BuildVersionedLaunchPolicyGrants(requestCtx, snapshot.Grants, snapshot.Revisions)
			},
		)

		ticker := time.NewTicker(launch.interval)
		defer ticker.Stop()
		ticks = ticker.C
	} else if launch != nil {
		if launch.backend == nil || launch.interval <= 0 {
			return fmt.Errorf("launch control requires a backend and a positive update interval")
		}

		previous, err := launch.backend.ReadLocal(ctx)
		if err != nil {
			return fmt.Errorf("read initial launch policy: %w", err)
		}
		if err := requireEmptyLaunchPolicy(previous); err != nil {
			return err
		}

		updater = newLaunchPolicyUpdater(
			func(at time.Time) ([]byte, error) {
				data, err := controller.BuildLaunchPolicyXML(launch.baseline, at)
				if err != nil {
					return nil, err
				}

				// The generator emits exactly one EXE collection in AuditOnly.
				audit := []byte(`Type="Exe" EnforcementMode="AuditOnly"`)
				if bytes.Count(data, audit) != 1 {
					return nil, fmt.Errorf("expected exactly one audit-only EXE collection")
				}
				return bytes.Replace(data, audit, []byte(`Type="Exe" EnforcementMode="Enabled"`), 1), nil
			},
			func(ctx context.Context, data []byte) error {
				if err := installLaunchPolicy(ctx, launch.backend, previous, data); err != nil {
					return err
				}
				previous = data
				return nil
			},
		)
		if err := updater.Update(ctx, time.Now()); err != nil {
			return fmt.Errorf("initialize launch control: %w", err)
		}

		ticker := time.NewTicker(launch.interval)
		defer ticker.Stop()
		ticks = ticker.C
	}

	if ready != nil {
		ready()
	}
	var requestClose func(context.Context, control.ObservationConnection) error
	if launch != nil && launch.brokerPipe != "" && launch.closeOnHelperLoss {
		requestClose = func(ctx context.Context, lost control.ObservationConnection) error {
			return sendHelperLossCloseRequest(ctx, activeRules.Registry(), lost,
				func(ctx context.Context, request observationpipe.HelperLossCloseRequest) error {
					dialCtx, cancelDial := context.WithTimeout(ctx, 5*time.Second)
					sender, err := observationpipe.Dial(dialCtx, launch.brokerPipe)
					cancelDial()
					if err != nil {
						return fmt.Errorf("connect to launch policy broker: %w", err)
					}
					defer sender.Close()

					requestCtx, cancelRequest := context.WithTimeout(ctx, 2*time.Minute+15*time.Second)
					defer cancelRequest()
					return sender.SendHelperLossClose(requestCtx, request)
				},
			)
		}
	}

	var requestRestart func(context.Context, control.ObservationConnection) error
	if launch != nil && launch.brokerPipe != "" && launch.restartOnHelperLoss {
		requestRestart = func(ctx context.Context, lost control.ObservationConnection) error {
			if _, ok := activeRules.Registry().Profile(lost.SID); !ok {
				return nil
			}

			dialCtx, cancelDial := context.WithTimeout(ctx, 5*time.Second)
			sender, err := observationpipe.Dial(dialCtx, launch.brokerPipe)
			cancelDial()
			if err != nil {
				return fmt.Errorf("connect to launch policy broker: %w", err)
			}
			defer sender.Close()

			requestCtx, cancelRequest := context.WithTimeout(ctx, 2*time.Minute+15*time.Second)
			defer cancelRequest()
			return sender.SendHelperRestart(requestCtx, observationpipe.HelperRestartRequest{
				ChildSID:  lost.SID,
				SessionID: lost.SessionID,
			})
		}
	}

	serveObservations := func(ctx context.Context) error {
		return serveWithLaunchPolicyAndHelperLoss(
			ctx, listener, intake, activeConsoleSession, time.Now,
			report, redeem, updater, ticks, requestClose, nil, requestRestart,
		)
	}

	if parentListener == nil {
		return serveObservations(ctx)
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	done := make(chan error, 2)
	go func() {
		done <- serveObservations(runCtx)
	}()
	reports := newParentReports(location, store, activeRules, readBrokerRules != nil)
	if readBrokerRules != nil {
		writeRules := newBrokerRuleWriter(runCtx, activeRules, readBrokerRules)
		if launch.updateBrokerLimit != nil {
			reports = reports.WithAppLimitUpdates(func(update control.AppLimitUpdate) (control.ChildRules, error) {
				return writeRules(func(ctx context.Context) (control.ChildRules, error) {
					return launch.updateBrokerLimit(ctx, update)
				})
			})
		}
		if launch.createBrokerApp != nil {
			reports = reports.WithChildAppRuleCreation(func(request control.ChildAppRuleCreate) (control.ChildRules, error) {
				return writeRules(func(ctx context.Context) (control.ChildRules, error) {
					return launch.createBrokerApp(ctx, request)
				})
			})
		}
		if launch.editBrokerApp != nil {
			reports = reports.WithChildAppRuleEditing(func(request control.ChildAppRuleEdit) (control.ChildRules, error) {
				return writeRules(func(ctx context.Context) (control.ChildRules, error) {
					return launch.editBrokerApp(ctx, request)
				})
			})
		}
		if launch.deleteBrokerApp != nil {
			reports = reports.WithChildAppRuleDeletion(func(request control.ChildAppRuleDelete) (control.ChildRules, error) {
				return writeRules(func(ctx context.Context) (control.ChildRules, error) {
					return launch.deleteBrokerApp(ctx, request)
				})
			})
		}
	}
	go func() {
		done <- serveParentPipe(runCtx, parentListener, parentLogin, reports)
	}()

	err = <-done
	cancel()
	<-done
	return err
}

func newParentReports(
	location *time.Location,
	store *sqlite.Ledger,
	activeRules *control.ActiveChildRules,
	useBrokerRules bool,
) control.ParentUsageReports {
	reports := control.NewParentUsageReports(location, store.DailyUsage, store.WeeklyUsage).
		WithChildProfiles(func(sid string) (managedapps.ChildProfile, bool) {
			return activeRules.Registry().Profile(sid)
		}).
		WithBonusGrants(store.GrantBonus)
	if useBrokerRules {
		return reports
	}
	return reports.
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
		})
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
func requireEmptyLaunchPolicy(data []byte) error {
	var document launchPolicyElement
	if err := xml.Unmarshal(data, &document); err != nil {
		return fmt.Errorf("read initial AppLocker XML: %w", err)
	}
	if document.XMLName != (xml.Name{Local: "AppLockerPolicy"}) {
		return fmt.Errorf("expected an AppLockerPolicy document")
	}
	for _, collection := range document.Children {
		if collection.XMLName.Local != "RuleCollection" || len(collection.Children) != 0 {
			return fmt.Errorf("launch control requires an empty initial AppLocker policy")
		}
	}
	return nil
}
