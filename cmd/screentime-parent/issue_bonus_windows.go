package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ProtonMail/gopenpgp/v3/crypto"

	"github.com/ebe542/go-screen-time/internal/bonusmessage"
)

func runIssueBonus(args []string, at time.Time, output io.Writer) error {
	flags := flag.NewFlagSet("issue-bonus", flag.ContinueOnError)
	flags.SetOutput(output)

	pcKeyPath := flags.String("pc-key", "", "PC public key file")
	parentKeyPath := flags.String("parent-key", "", "parent private key file")
	pcID := flags.String("pc", "", "target PC ID")
	childID := flags.String("child", "", "target child ID")
	appID := flags.String("app", "", "app ID for an app-specific bonus")
	minutes := flags.Int64("minutes", 0, "bonus minutes")
	validFor := flags.Duration("valid-for", 0, "message validity duration, e.g. 30m")
	outPath := flags.String("out", "", "output .gstbonus file")

	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("issue-bonus accepts flags only")
	}
	if *pcKeyPath == "" || *parentKeyPath == "" {
		return errors.New("-pc-key and -parent-key are required")
	}
	if *validFor <= 0 {
		return errors.New("-valid-for must be positive")
	}
	if !strings.EqualFold(filepath.Ext(*outPath), ".gstbonus") {
		return errors.New("-out must name a .gstbonus file")
	}

	recipient, err := readIssueBonusKey(*pcKeyPath)
	if err != nil {
		return fmt.Errorf("read PC public key: %w", err)
	}
	signer, err := readIssueBonusKey(*parentKeyPath)
	if err != nil {
		return fmt.Errorf("read parent private key: %w", err)
	}

	message, err := bonusmessage.IssueCompactBonusMessage(recipient, signer, bonusmessage.BonusRequest{
		PCID:      *pcID,
		ChildID:   *childID,
		AppID:     *appID,
		Minutes:   *minutes,
		ExpiresAt: at.Add(*validFor),
	}, at)
	if err != nil {
		return fmt.Errorf("issue bonus message: %w", err)
	}

	file, err := os.OpenFile(*outPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("create bonus file: %w", err)
	}
	_, writeErr := file.Write(message)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return fmt.Errorf("write bonus file: %w", errors.Join(err, os.Remove(*outPath)))
	}
	return nil
}

func readIssueBonusKey(path string) (*crypto.Key, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return crypto.NewKeyFromArmored(string(data))
}
