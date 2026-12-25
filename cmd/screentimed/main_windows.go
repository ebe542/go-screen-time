// Command screentimed runs the local observation service on Windows.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"time"

	"golang.org/x/sys/windows/svc"

	"github.com/ebe542/go-screen-time/internal/control"
	"github.com/ebe542/go-screen-time/internal/managedapps"
	"github.com/ebe542/go-screen-time/internal/observationpipe"
	"github.com/ebe542/go-screen-time/internal/observationservice"
)

const windowsServiceName = "GoScreenTime"

func main() {

	if len(os.Args) > 1 && os.Args[1] == "initialize-rules" {
		isService, err := svc.IsWindowsService()
		if err != nil {
			log.Fatalf("detect Windows service mode: %v", err)
		}
		if isService {
			log.Fatal("initialize-rules must be run from a console")
		}
		if err := runRuleInitializationCommand(os.Args[2:], initializeRules); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return
			}
			log.Fatal(err)
		}
		log.Print("Rule initialization complete.")
		return
	}

	if len(os.Args) > 1 && os.Args[1] == "migrate-rules" {
		isService, err := svc.IsWindowsService()
		if err != nil {
			log.Fatalf("detect Windows service mode: %v", err)
		}
		if isService {
			log.Fatal("migrate-rules must be run from a console")
		}
		if err := runRuleMigrationCommand(os.Args[2:], migrateLegacyRules); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return
			}
			log.Fatal(err)
		}
		log.Print("Rule migration complete.")
		return
	}

	configPath := flag.String("config", "", "path to the child profile JSON file")
	dbPath := flag.String("db", "", "path to the SQLite usage database")
	pipeName := flag.String("pipe", `\\.\pipe\go-screen-time-observations`, "local observation pipe")
	launchBaseline := flag.String("launch-baseline", "", "Windows baseline JSON for the Hyper-V launch control test")
	probeService := flag.String("launch-probe-service", "", "VM test service mode: server, client, or other-client")
	probeClient := flag.Bool("launch-probe", false, "send a launch policy probe from the console")
	brokerConfig := flag.String("launch-broker-config", "", "absolute path to the launch policy broker JSON config")
	brokerRulesDB := flag.String("launch-broker-rules-db", "", "absolute path to the launch policy broker rule database")
	probeGrantChild := flag.String("launch-probe-grant-child", "", "child SID for the launch grants smoke test")
	brokerJournal := flag.String("launch-broker-journal", "", "absolute path to the launch policy journal")
	probeRevoke := flag.Bool("launch-probe-revoke", false, "send an empty grant list in the launch grants smoke test")
	enableLaunchBroker := flag.Bool("enable-launch-broker", false, "publish launch grants from the registered observation service")
	enableHelperLossClose := flag.Bool(
		"enable-helper-loss-close", false,
		"request closure of timed apps when the session helper remains unavailable",
	)
	enableHelperRestart := flag.Bool(
		"enable-helper-restart", false,
		"restart the monitoring helper after it disconnects",
	)
	serviceLog := flag.String("service-log", "", "write service diagnostics to this file")
	useBrokerRules := flag.Bool("use-broker-rules", false, "load child rules from the launch policy broker")
	flag.Parse()

	if *brokerConfig != "" && *brokerRulesDB != "" {
		log.Fatal("choose either -launch-broker-config or -launch-broker-rules-db")
	}
	brokerMode := *brokerConfig != "" || *brokerRulesDB != ""

	if err := validateBrokerRulesMode(*useBrokerRules, *enableLaunchBroker); err != nil {
		log.Fatal(err)
	}

	if *serviceLog != "" {
		if !filepath.IsAbs(*serviceLog) {
			log.Fatal("-service-log requires an absolute path")
		}
		file, err := os.OpenFile(*serviceLog, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			log.Fatalf("open service log: %v", err)
		}
		defer file.Close()
		log.SetOutput(file)
	}

	isService, err := svc.IsWindowsService()
	if err != nil {
		log.Fatalf("detect Windows service mode: %v", err)
	}

	if *enableLaunchBroker &&
		(!isService || brokerMode || *probeService != "" || *probeClient || *launchBaseline != "") {
		log.Fatal("-enable-launch-broker requires the regular registered observation service")
	}

	if *enableHelperLossClose && !*enableLaunchBroker {
		log.Fatal("-enable-helper-loss-close requires -enable-launch-broker")
	}

	if *enableHelperRestart && !*enableLaunchBroker {
		log.Fatal("-enable-helper-restart requires -enable-launch-broker")
	}

	if *probeGrantChild != "" && (*probeService != "client" || *probeClient || brokerMode) {
		log.Fatal("-launch-probe-grant-child requires -launch-probe-service client")
	}

	if *probeRevoke && *probeGrantChild == "" {
		log.Fatal("-launch-probe-revoke requires -launch-probe-grant-child")
	}

	if brokerMode != (*brokerJournal != "") {
		log.Fatal("a launch broker configuration source and -launch-broker-journal must be supplied together")
	}

	if brokerMode {
		if !isService {
			log.Fatal("launch broker mode requires a registered Windows service")
		}
		if *probeService != "" || *probeClient {
			log.Fatal("choose either launch broker mode or a launch probe mode")
		}

		handler := serviceHandler{
			run: func(ctx context.Context, ready func()) error {
				return runLaunchPolicyBroker(ctx, *brokerConfig, *brokerRulesDB, ready,
					func(
						ctx context.Context,
						ready func(),
						build func(map[string][]string, map[string]string) ([]byte, error),
						closeApps func(context.Context, observationpipe.HelperLossCloseRequest) error,
						restartHelper func(context.Context, observationpipe.HelperRestartRequest) error,
						readRules func(context.Context) ([]managedapps.ChildProfile, error),
						updateLimit func(context.Context, control.AppLimitUpdate) (control.ChildRules, error),
						createApp func(context.Context, control.ChildAppRuleCreate) (control.ChildRules, error),
						editApp func(context.Context, control.ChildAppRuleEdit) (control.ChildRules, error),
						deleteApp func(context.Context, control.ChildAppRuleDelete) (control.ChildRules, error),
						readObservationSettings func(context.Context) (json.RawMessage, error),
					) error {
						return serveLaunchBrokerImports(ctx, ready, *brokerJournal, build, closeApps, restartHelper,
							readRules, updateLimit, createApp, editApp, deleteApp, readObservationSettings)
					},
					startWindowsHelperLossClose,
					startWindowsHelperRestart,
				)
			},
		}
		if err := svc.Run(observationpipe.LaunchPolicyServiceName, handler); err != nil {
			log.Fatalf("run launch policy broker service: %v", err)
		}
		return
	}

	if *probeService != "" && *probeClient {
		log.Fatal("choose one launch probe mode")
	}
	if *probeService != "" {
		if !isService {
			log.Fatal("-launch-probe-service requires a registered Windows service")
		}
		probe := sendLaunchProbe
		if *probeGrantChild != "" {
			probe = func(ctx context.Context) error {
				if *probeRevoke {
					return checkLaunchRevokeSmoke(ctx, *probeGrantChild, sendLaunchSmokeGrants)
				}
				return sendLaunchGrantSmoke(ctx, *probeGrantChild)
			}
		}
		name, handler, err := launchProbeServiceHandler(*probeService, probe, serveLaunchProbe)
		if err != nil {
			log.Fatal(err)
		}
		if err := svc.Run(name, handler); err != nil {
			log.Fatalf("run launch probe service: %v", err)
		}
		return
	}
	if *probeClient {
		if isService {
			log.Fatal("-launch-probe requires a console")
		}
		if err := sendLaunchProbe(context.Background()); err != nil {
			log.Fatal(err)
		}
		log.Print("Launch policy probe accepted.")
		return
	}

	if *dbPath == "" {
		log.Fatal("-db is required")
	}
	if *configPath == "" && !*useBrokerRules {
		log.Fatal("-config is required unless -use-broker-rules is enabled")
	}

	if isService {
		if *launchBaseline != "" {
			log.Fatal("-launch-baseline is available only in the Hyper-V console test")
		}
		handler := serviceHandler{
			run: func(ctx context.Context, ready func()) error {
				if !filepath.IsAbs(*dbPath) || (*configPath != "" && !filepath.IsAbs(*configPath)) {
					return errors.New("windows service requires absolute database and configuration paths")
				}
				if *enableLaunchBroker {
					return observationservice.RunWithLaunchBroker(
						ctx, *configPath, *dbPath, *pipeName, launchPolicyProbePipe, *enableHelperLossClose,
						*enableHelperRestart, *useBrokerRules, time.Local, logReport, ready,
					)
				}
				return observationservice.RunWithReadiness(
					ctx, *configPath, *dbPath, *pipeName, time.Local, logReport, ready,
				)
			},
		}
		if err := svc.Run(windowsServiceName, handler); err != nil {
			log.Fatalf("run Windows service: %v", err)
		}
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	if *launchBaseline == "" {
		err = observationservice.RunConsole(ctx, *configPath, *dbPath, *pipeName, time.Local, logReport)
	} else {
		err = observationservice.RunConsoleWithLaunchControl(
			ctx, *configPath, *dbPath, *pipeName, *launchBaseline, time.Local, logReport,
		)
	}

	if err != nil && !errors.Is(err, context.Canceled) {
		log.Fatal(err)
	}
}

func logReport(report observationservice.Report) {
	if report.Err != nil {
		log.Printf("connection %d: %v", report.ConnectionID, report.Err)
	}
	if report.Disconnected {
		log.Printf("connection %d closed", report.ConnectionID)
		return
	}
	if report.Decision != "" {
		log.Printf("connection %d: %s %q", report.ConnectionID,
			report.Decision, report.Observation.ExecutablePath)
	}
}

func validateBrokerRulesMode(useBrokerRules, enableLaunchBroker bool) error {
	if useBrokerRules && !enableLaunchBroker {
		return errors.New("-use-broker-rules requires -enable-launch-broker")
	}
	return nil
}
