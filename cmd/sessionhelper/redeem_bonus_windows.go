package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const defaultBonusPipe = `\\.\pipe\go-screen-time-observations`
const maxBonusFileSize = 32 * 1024

type bonusPipeClient interface {
	VerifyGoScreenTimeService() error
	SendBonus(context.Context, []byte) error
	ReadBonusResult(context.Context) (bool, error)
	Close() error
}

func runRedeemBonus(
	ctx context.Context,
	args []string,
	output io.Writer,
	dial func(context.Context, string) (bonusPipeClient, error),
) error {
	flags := flag.NewFlagSet("redeem-bonus", flag.ContinueOnError)
	flags.SetOutput(output)
	pipeName := flags.String("pipe", defaultBonusPipe, "local GoScreenTime service pipe")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 1 || !strings.EqualFold(filepath.Ext(flags.Arg(0)), ".gstbonus") {
		return errors.New("usage: sessionhelper redeem-bonus [-pipe name] <file.gstbonus>")
	}

	message, err := readBonusFile(flags.Arg(0))
	if err != nil {
		return fmt.Errorf("read bonus file: %w", err)
	}

	exchangeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	client, err := dial(exchangeCtx, *pipeName)
	if err != nil {
		return fmt.Errorf("connect to GoScreenTime service: %w", err)
	}
	defer client.Close()

	if err := client.VerifyGoScreenTimeService(); err != nil {
		return fmt.Errorf("verify GoScreenTime service: %w", err)
	}
	if err := client.SendBonus(exchangeCtx, message); err != nil {
		return fmt.Errorf("send bonus message: %w", err)
	}
	accepted, err := client.ReadBonusResult(exchangeCtx)
	if err != nil {
		return fmt.Errorf("read bonus result: %w", err)
	}
	if !accepted {
		return errors.New("bonus was not redeemed")
	}
	_, err = fmt.Fprintln(output, "Bonus redeemed.")
	return err
}

func readBonusFile(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	message, err := io.ReadAll(io.LimitReader(file, maxBonusFileSize+1))
	if err != nil {
		return nil, err
	}
	if len(message) == 0 || len(message) > maxBonusFileSize {
		return nil, errors.New("bonus file must contain between 1 byte and 32 KiB")
	}
	return message, nil
}
