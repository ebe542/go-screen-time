package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/ebe542/go-screen-time/internal/observationpipe"
	"github.com/ebe542/go-screen-time/internal/usage"
)

const defaultParentPipe = `\\.\pipe\go-screen-time-observations-parent`

type parentUsageClient interface {
	Login(context.Context, string) error
	DailyUsage(context.Context, string, time.Time) (usage.DailyUsage, error)
	Close() error
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	err := runParentUsage(ctx, os.Args[1:], time.Local, os.Stdout,
		func(ctx context.Context, pipeName string) (parentUsageClient, error) {
			return observationpipe.DialParent(ctx, pipeName)
		}, readParentPassword)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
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
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 || strings.TrimSpace(*child) == "" {
		return errors.New("provide a child SID with -child and no positional arguments")
	}
	day, err := time.ParseInLocation(time.DateOnly, *date, location)
	if err != nil {
		return errors.New("provide a valid local date with -date YYYY-MM-DD")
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
	report, err := client.DailyUsage(requestCtx, *child, day)
	if err != nil {
		return fmt.Errorf("read daily usage: %w", err)
	}

	if _, err := fmt.Fprintf(output, "%s  Total: %s\n", day.Format(time.DateOnly), report.Actual); err != nil {
		return err
	}
	for _, app := range report.Apps {
		if _, err := fmt.Fprintf(output, "  %s  %s\n", app.AppID, app.Actual); err != nil {
			return err
		}
	}
	return nil
}

func readParentPassword() (string, error) {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return "", errors.New("open a Windows terminal to enter the parent password")
	}
	fmt.Fprint(os.Stderr, "Parent password: ")
	password, err := term.ReadPassword(fd)
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", err
	}
	defer clear(password)
	return string(password), nil
}
