package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/ebe542/go-screen-time/internal/control"
	"github.com/ebe542/go-screen-time/internal/observationpipe"
	"github.com/ebe542/go-screen-time/internal/usage"
)

const defaultParentPipe = `\\.\pipe\go-screen-time-observations-parent`

type parentUsageClient interface {
	Login(context.Context, string) error
	Close() error
	DailyUsage(context.Context, string, time.Time) (usage.DailyUsage, error)
	WeeklyUsage(context.Context, string, string) ([]usage.DatedDailyUsage, error)
	ChildRules(context.Context, string) (control.ChildRules, error)
	UpdateAppLimit(context.Context, control.AppLimitUpdate) (control.ChildRules, error)
	ResetAppLimit(context.Context, control.AppLimitReset) (control.ChildRules, error)
	CreateChildAppRule(context.Context, control.ChildAppRuleCreate) (control.ChildRules, error)
	DeleteChildAppRule(context.Context, control.ChildAppRuleDelete) (control.ChildRules, error)
	EditChildAppRule(context.Context, control.ChildAppRuleEdit) (control.ChildRules, error)
	GrantBonus(context.Context, control.ParentBonusGrant) error
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	args := os.Args[1:]
	var err error
	if len(args) > 0 && args[0] == "issue-bonus" {
		err = runIssueBonus(args[1:], time.Now(), os.Stdout)
	} else if len(args) > 0 && args[0] == "hash-password" {
		if len(args) != 1 {
			err = errors.New("usage: screentime-parent hash-password")
		} else {
			err = runHashPassword(os.Stdout, readParentPassword)
		}
	} else {
		err = runParentUsage(ctx, args, time.Local, os.Stdout,
			func(ctx context.Context, pipeName string) (parentUsageClient, error) {
				return observationpipe.DialParent(ctx, pipeName)
			},
			func() (string, error) {
				return readParentPassword("Parent password: ")
			},
		)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func readAppRuleFile(path string) (control.AppRuleInput, error) {
	file, err := os.Open(path)
	if err != nil {
		return control.AppRuleInput{}, err
	}
	defer file.Close()

	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()

	var input *control.AppRuleInput
	if err := decoder.Decode(&input); err != nil {
		return control.AppRuleInput{}, err
	}
	if input == nil {
		return control.AppRuleInput{}, errors.New("expected an app rule object")
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return control.AppRuleInput{}, errors.New("expected exactly one app rule object")
	}
	return *input, nil
}

func runParentUsage(
	ctx context.Context,
	args []string,
	location *time.Location,
	output io.Writer,
	dial func(context.Context, string) (parentUsageClient, error),
	readPassword func() (string, error),
) error {
	flags := flag.NewFlagSet("screentime-parent", flag.ContinueOnError)
	flags.SetOutput(output)
	child := flags.String("child", "", "Windows SID of the child")
	date := flags.String("date", "", "local date in YYYY-MM-DD format")
	pipeName := flags.String("pipe", defaultParentPipe, "local parent pipe name")
	week := flags.Bool("week", false, "show seven days starting on the given date")
	rules := flags.Bool("rules", false, "show the child's active rules as JSON")
	setAppLimit := flags.Bool("set-app-limit", false, "change the daily limit of one app")
	appID := flags.String("app", "", "app ID for -set-app-limit")
	minutes := flags.Int64("minutes", -1, "new daily limit in minutes")
	revision := flags.String("revision", "", "current revision from -rules")
	resetAppLimit := flags.Bool("reset-app-limit", false, "restore the configured daily limit of one app")
	createPath := flags.String("create-app-rule", "", "add an app rule from a JSON file")
	deleteAppRule := flags.Bool("delete-app-rule", false, "delete a stored app rule")
	editPath := flags.String("edit-app-rule", "", "edit an app rule using a JSON file")
	grantBonus := flags.Bool("grant-bonus", false, "grant bonus minutes for the current day")

	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 || strings.TrimSpace(*child) == "" {
		return errors.New("provide a child SID with -child and no positional arguments")
	}
	var usageFlagSet, updateFlagSet, minutesFlagSet bool
	var createFlagSet, appFlagSet, editFlagSet, revisionFlagSet bool
	flags.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "week", "date":
			usageFlagSet = true
		case "app":
			updateFlagSet = true
			appFlagSet = true
		case "minutes":
			updateFlagSet = true
			minutesFlagSet = true
		case "revision":
			updateFlagSet = true
			revisionFlagSet = true
		case "create-app-rule":
			createFlagSet = true
		case "edit-app-rule":
			editFlagSet = true
		}
	})

	var day time.Time
	var newApp control.AppRuleInput

	switch {
	case *grantBonus:
		if createFlagSet || editFlagSet || *deleteAppRule || *rules ||
			*setAppLimit || *resetAppLimit || usageFlagSet || revisionFlagSet {
			return errors.New("-grant-bonus cannot be combined with other operations or -revision")
		}
		if *minutes <= 0 {
			return errors.New("-grant-bonus requires positive -minutes")
		}
		if appFlagSet && strings.TrimSpace(*appID) == "" {
			return errors.New("-app requires an app ID")
		}
	case *deleteAppRule:
		if createFlagSet || *setAppLimit || *resetAppLimit || *rules || usageFlagSet || minutesFlagSet {
			return errors.New("-delete-app-rule cannot be combined with other operations or -minutes")
		}
		if strings.TrimSpace(*appID) == "" || strings.TrimSpace(*revision) == "" {
			return errors.New("-delete-app-rule requires -app and -revision")
		}
	case createFlagSet || editFlagSet:
		if (createFlagSet && editFlagSet) || *deleteAppRule || *rules ||
			*setAppLimit || *resetAppLimit || usageFlagSet || appFlagSet || minutesFlagSet {
			return errors.New("choose only one app rule operation and omit -app, -minutes, -week and -date")
		}
		option, path := "-create-app-rule", *createPath
		if editFlagSet {
			option, path = "-edit-app-rule", *editPath
		}
		if strings.TrimSpace(path) == "" || strings.TrimSpace(*revision) == "" {
			return fmt.Errorf("%s requires a JSON file and -revision", option)
		}
		input, err := readAppRuleFile(path)
		if err != nil {
			return fmt.Errorf("read app rule file: %w", err)
		}
		newApp = input
	case *resetAppLimit:
		if *setAppLimit || *rules || usageFlagSet || minutesFlagSet {
			return errors.New("-reset-app-limit cannot be combined with -set-app-limit, -rules, -week, -date or -minutes")
		}
		if strings.TrimSpace(*appID) == "" || strings.TrimSpace(*revision) == "" {
			return errors.New("-reset-app-limit requires -app and -revision")
		}
	case *setAppLimit:
		if *rules || usageFlagSet {
			return errors.New("-set-app-limit cannot be combined with -rules, -week or -date")
		}
		if strings.TrimSpace(*appID) == "" || *minutes < 0 || strings.TrimSpace(*revision) == "" {
			return errors.New("-set-app-limit requires -app, -minutes (zero or more), and -revision")
		}
	case updateFlagSet:
		return errors.New("-app and -revision require -set-app-limit or -reset-app-limit; -minutes requires -set-app-limit")
	case *rules:
		if usageFlagSet {
			return errors.New("-rules cannot be combined with -week or -date")
		}
	default:
		parsedDay, err := time.ParseInLocation(time.DateOnly, *date, location)
		if err != nil {
			return errors.New("provide a valid local date with -date YYYY-MM-DD")
		}
		day = parsedDay
	}

	dialCtx, stopDial := context.WithTimeout(ctx, 5*time.Second)
	client, err := dial(dialCtx, *pipeName)
	stopDial()
	if err != nil {
		return fmt.Errorf("connect to parent service: %w", err)
	}
	defer client.Close()

	password, err := readPassword()
	if err != nil {
		return fmt.Errorf("read parent password: %w", err)
	}

	requestCtx, stopRequest := context.WithTimeout(ctx, 5*time.Second)
	defer stopRequest()
	if err := client.Login(requestCtx, password); err != nil {
		return fmt.Errorf("authenticate parent: %w", err)
	}

	if *grantBonus {
		if err := client.GrantBonus(requestCtx, control.ParentBonusGrant{
			ChildID: *child,
			AppID:   *appID,
			Minutes: *minutes,
		}); err != nil {
			return fmt.Errorf("grant bonus time: %w", err)
		}

		if *appID == "" {
			_, err := fmt.Fprintf(output, "Granted %d bonus minutes to the shared budget.\n", *minutes)
			return err
		}
		_, err := fmt.Fprintf(output, "Granted %d bonus minutes to %s.\n", *minutes, *appID)
		return err
	}

	if editFlagSet {
		result, err := client.EditChildAppRule(requestCtx, control.ChildAppRuleEdit{
			ChildID:          *child,
			ExpectedRevision: *revision,
			App:              newApp,
		})
		if errors.Is(err, control.ErrChildRulesConflict) {
			return fmt.Errorf("%w; run -rules to get the current revision", err)
		}
		if err != nil {
			return fmt.Errorf("edit app rule: %w", err)
		}
		return printChildRules(output, result)
	}

	if *deleteAppRule {
		result, err := client.DeleteChildAppRule(requestCtx, control.ChildAppRuleDelete{
			ChildID:          *child,
			AppID:            *appID,
			ExpectedRevision: *revision,
		})
		if errors.Is(err, control.ErrChildRulesConflict) {
			return fmt.Errorf("%w; run -rules to get the current revision", err)
		}
		if err != nil {
			return fmt.Errorf("delete app rule: %w", err)
		}
		return printChildRules(output, result)
	}

	if createFlagSet {
		result, err := client.CreateChildAppRule(requestCtx, control.ChildAppRuleCreate{
			ChildID:          *child,
			ExpectedRevision: *revision,
			App:              newApp,
		})
		if errors.Is(err, control.ErrChildRulesConflict) {
			return fmt.Errorf("%w; run -rules to get the current revision", err)
		}
		if err != nil {
			return fmt.Errorf("create app rule: %w", err)
		}
		return printChildRules(output, result)
	}

	if *week {
		days, err := client.WeeklyUsage(requestCtx, *child, *date)
		if err != nil {
			return fmt.Errorf("read weekly usage: %w", err)
		}
		for _, entry := range days {
			if err := printDailyUsage(output, entry.Date, entry.DailyUsage); err != nil {
				return err
			}
		}
		return nil
	}

	if *setAppLimit {
		result, err := client.UpdateAppLimit(requestCtx, control.AppLimitUpdate{
			ChildID:          *child,
			AppID:            *appID,
			LimitMinutes:     *minutes,
			ExpectedRevision: *revision,
		})
		if errors.Is(err, control.ErrChildRulesConflict) {
			return fmt.Errorf("%w; run -rules to get the current revision", err)
		}
		if err != nil {
			return fmt.Errorf("update app limit: %w", err)
		}
		return printChildRules(output, result)
	}

	if *resetAppLimit {
		result, err := client.ResetAppLimit(requestCtx, control.AppLimitReset{
			ChildID:          *child,
			AppID:            *appID,
			ExpectedRevision: *revision,
		})
		if errors.Is(err, control.ErrChildRulesConflict) {
			return fmt.Errorf("%w; run -rules to get the current revision", err)
		}
		if err != nil {
			return fmt.Errorf("reset app limit: %w", err)
		}
		return printChildRules(output, result)
	}

	if *rules {
		result, err := client.ChildRules(requestCtx, *child)
		if err != nil {
			return fmt.Errorf("read child rules: %w", err)
		}
		return printChildRules(output, result)
	}

	report, err := client.DailyUsage(requestCtx, *child, day)
	if err != nil {
		return fmt.Errorf("read daily usage: %w", err)
	}
	return printDailyUsage(output, day.Format(time.DateOnly), report)
}

func printChildRules(output io.Writer, rules control.ChildRules) error {
	encoder := json.NewEncoder(output)
	encoder.SetIndent("", "  ")
	return encoder.Encode(rules)
}

func readParentPassword(prompt string) (string, error) {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return "", errors.New("open a Windows terminal to enter the parent password")
	}
	fmt.Fprint(os.Stderr, prompt)
	password, err := term.ReadPassword(fd)
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", err
	}
	defer clear(password)
	return string(password), nil
}

func runHashPassword(output io.Writer, readPassword func(string) (string, error)) error {
	password, err := readPassword("New parent password: ")
	if err != nil {
		return fmt.Errorf("read new parent password: %w", err)
	}
	if password == "" {
		return errors.New("parent password must not be empty")
	}

	confirmation, err := readPassword("Repeat parent password: ")
	if err != nil {
		return fmt.Errorf("read password confirmation: %w", err)
	}
	if password != confirmation {
		return errors.New("parent passwords do not match")
	}

	verifier, err := control.HashParentPassword(password)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(output, verifier)
	return err
}

func printDailyUsage(output io.Writer, date string, report usage.DailyUsage) error {
	if _, err := fmt.Fprintf(output, "%s  Total: %s\n", date, report.Actual); err != nil {
		return err
	}
	for _, app := range report.Apps {
		if _, err := fmt.Fprintf(output, "  %s  %s\n", app.AppID, app.Actual); err != nil {
			return err
		}
	}
	return nil
}
