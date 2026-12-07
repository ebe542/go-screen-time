package main

import (
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ProtonMail/gopenpgp/v3/crypto"
	"github.com/ProtonMail/gopenpgp/v3/profile"

	"github.com/ebe542/go-screen-time/internal/bonusmessage"
)

func TestRunIssueBonusWritesVerifiableFile(t *testing.T) {
	pgp := crypto.PGPWithProfile(profile.RFC9580())
	pc := generateIssueBonusTestKey(t, pgp, "pc")
	parent := generateIssueBonusTestKey(t, pgp, "parent")
	pcPublic, err := pc.ToPublic()
	if err != nil {
		t.Fatal(err)
	}
	parentPublic, err := parent.ToPublic()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	pcKeyPath := filepath.Join(dir, "pc.asc")
	parentKeyPath := filepath.Join(dir, "parent.asc")
	outputPath := filepath.Join(dir, "writer.gstbonus")
	writeIssueBonusTestKey(t, pcKeyPath, pcPublic)
	writeIssueBonusTestKey(t, parentKeyPath, parent)
	at := time.Now().UTC().Truncate(time.Second).Add(time.Minute)
	args := []string{
		"-pc-key", pcKeyPath, "-parent-key", parentKeyPath,
		"-pc", "family-pc", "-child", "child-a", "-app", "writer",
		"-minutes", "17", "-valid-for", "30m", "-out", outputPath,
	}
	if err := runIssueBonus(args, at, io.Discard); err != nil {
		t.Fatalf("issue bonus file: %v", err)
	}
	message, err := os.ReadFile(outputPath)
	if err != nil {
		t.Fatalf("read bonus file: %v", err)
	}
	trusted := []*crypto.Key{parentPublic}
	apps := []string{"writer"}
	grant, err := bonusmessage.VerifyCompactBonusMessage(message, pc, trusted, "family-pc", "child-a", apps, at.Add(29*time.Minute))
	if err != nil {
		t.Fatalf("verify bonus file before expiry: %v", err)
	}
	if grant.ChildID != "child-a" || grant.AppID != "writer" || grant.Duration != 17*time.Minute {
		t.Errorf("unexpected bonus grant: %+v", grant)
	}
	if _, err := bonusmessage.VerifyCompactBonusMessage(message, pc, trusted, "family-pc", "child-a", apps, at.Add(30*time.Minute)); err == nil {
		t.Error("bonus file was accepted at expiry")
	}
}

func generateIssueBonusTestKey(t *testing.T, pgp *crypto.PGPHandle, name string) *crypto.Key {
	t.Helper()
	key, err := pgp.KeyGeneration().AddUserId(name, name+"@example.com").New().GenerateKey()
	if err != nil {
		t.Fatalf("generate %s key: %v", name, err)
	}
	return key
}

func writeIssueBonusTestKey(t *testing.T, path string, key *crypto.Key) {
	t.Helper()
	armored, err := key.Armor()
	if err != nil {
		t.Fatalf("armor test key: %v", err)
	}
	if err := os.WriteFile(path, []byte(armored), 0o600); err != nil {
		t.Fatalf("write test key: %v", err)
	}
}
