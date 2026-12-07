package observationservice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ProtonMail/gopenpgp/v3/crypto"
	"github.com/ProtonMail/gopenpgp/v3/profile"

	"github.com/ebe542/go-screen-time/internal/bonusmessage"
	"github.com/ebe542/go-screen-time/internal/control"
	"github.com/ebe542/go-screen-time/internal/managedapps"
	"github.com/ebe542/go-screen-time/internal/observationpipe"
	"github.com/ebe542/go-screen-time/internal/storage/sqlite"
)

func TestBonusRedemptionUsesPipeSIDAndActiveApps(t *testing.T) {
	const pcID = "family-pc"
	const childSID = "S-1-5-21-100-200-300-1200"
	const otherSID = "S-1-5-21-100-200-300-1201"
	writer := managedapps.App{ID: "writer", ExecutablePaths: []string{`C:\School\writer.exe`}}
	registry, err := managedapps.NewRegistry([]managedapps.ChildProfile{
		{SID: childSID, Apps: []managedapps.App{writer}},
		{SID: otherSID, Apps: []managedapps.App{writer}},
	})
	if err != nil {
		t.Fatal(err)
	}
	rules := control.NewActiveChildRules(registry, nil)
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "usage.db"), time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	pgp := crypto.PGPWithProfile(profile.RFC9580())
	pc, pcPublic := bonusRedemptionTestKeys(t, pgp, "pc")
	parent, parentPublic := bonusRedemptionTestKeys(t, pgp, "parent")
	at := time.Now().UTC().Truncate(time.Second).Add(time.Minute)
	redeem := newBonusRedemptionHandler(store, rules, pcID, pc, []*crypto.Key{parentPublic})

	issue := func(appID string) []byte {
		t.Helper()
		message, err := bonusmessage.IssueCompactBonusMessage(pcPublic, parent, bonusmessage.BonusRequest{
			PCID: pcID, ChildID: childSID, AppID: appID, Minutes: 17, ExpiresAt: at.Add(time.Hour),
		}, at)
		if err != nil {
			t.Fatalf("issue bonus for %s: %v", appID, err)
		}
		return message
	}
	child := observationpipe.PeerIdentity{SID: childSID}
	other := observationpipe.PeerIdentity{SID: otherSID}
	message := issue(writer.ID)
	if err := redeem(other, message, at); err == nil {
		t.Error("message was accepted from a different child account")
	}
	if err := redeem(child, issue("unknown-app"), at); err == nil {
		t.Error("message was accepted for an app outside the active rules")
	}
	if err := redeem(child, message, at); err != nil {
		t.Fatalf("message for the correct child and app was rejected: %v", err)
	}
	if err := redeem(child, message, at); err == nil {
		t.Error("message was accepted twice")
	}
	for _, check := range []struct {
		sid, app string
		want     time.Duration
	}{
		{childSID, writer.ID, 17 * time.Minute},
		{otherSID, writer.ID, 0},
		{childSID, "unknown-app", 0},
	} {
		bonuses, err := store.BonusesFor(check.sid, check.app, at)
		if err != nil {
			t.Fatal(err)
		}
		if bonuses.App.Granted != check.want || bonuses.Shared.Granted != 0 {
			t.Errorf("bonuses for %s/%s = %+v, want %s app bonus only", check.sid, check.app, bonuses, check.want)
		}
	}
}

func TestServeRedeemsBonusOnceOverNamedPipe(t *testing.T) {
	sid, sessionID := testWindowsIdentity(t)
	const pcID = "family-pc"
	const executable = `C:\Games\Example\game.exe`
	at := time.Now().UTC().Truncate(time.Second).Add(time.Minute)
	rules := control.NewActiveChildRules(testServiceRegistry(t, sid, executable), nil)
	store, err := sqlite.Open(filepath.Join(t.TempDir(), "usage.db"), time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	controller, err := control.NewControllerWithActiveRules(rules, store, 15*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	pgp := crypto.PGPWithProfile(profile.RFC9580())
	pc, pcPublic := bonusRedemptionTestKeys(t, pgp, "pc")
	parent, parentPublic := bonusRedemptionTestKeys(t, pgp, "parent")
	redeem := newBonusRedemptionHandler(store, rules, pcID, pc, []*crypto.Key{parentPublic})
	issue := func(expiresAt time.Time) []byte {
		t.Helper()
		message, err := bonusmessage.IssueCompactBonusMessage(pcPublic, parent, bonusmessage.BonusRequest{
			PCID: pcID, ChildID: sid, AppID: "game", Minutes: 17, ExpiresAt: expiresAt,
		}, at.Add(-time.Second))
		if err != nil {
			t.Fatalf("issue bonus message: %v", err)
		}
		return message
	}
	valid := issue(at.Add(time.Hour))
	expired := issue(at)

	name := fmt.Sprintf(`\\.\pipe\go-screen-time-bonus-test-%d-%d`, os.Getpid(), time.Now().UnixNano())
	listener, err := observationpipe.Listen(name)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	done := make(chan error, 1)
	go func() {
		done <- ServeWithBonusRedemption(ctx, listener, control.NewObservationIntake(controller),
			func() (string, error) { return sessionID, nil }, func() time.Time { return at }, nil, redeem)
	}()
	defer func() {
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Errorf("service stopped with %v, want context cancellation", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("service did not stop after cancellation")
		}
	}()
	sender, err := observationpipe.Dial(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	defer sender.Close()
	for _, tt := range []struct {
		name    string
		message []byte
		want    bool
	}{
		{"expired at service time", expired, false},
		{"valid", valid, true},
		{"replay", valid, false},
	} {
		if err := sender.SendBonus(ctx, tt.message); err != nil {
			t.Fatalf("send %s message: %v", tt.name, err)
		}
		accepted, err := sender.ReadBonusResult(ctx)
		if err != nil {
			t.Fatalf("read %s result: %v", tt.name, err)
		}
		if accepted != tt.want {
			t.Errorf("%s message accepted = %t, want %t", tt.name, accepted, tt.want)
		}
	}
	bonuses, err := store.BonusesFor(sid, "game", at)
	if err != nil {
		t.Fatal(err)
	}
	if bonuses.App.Granted != 17*time.Minute || bonuses.Shared.Granted != 0 {
		t.Errorf("credited bonuses = %+v, want exactly 17m for game only", bonuses)
	}
}

func TestRunWithReadinessLoadsBonusKeys(t *testing.T) {
	pgp := crypto.PGPWithProfile(profile.RFC9580())
	pc, pcPublic := bonusRedemptionTestKeys(t, pgp, "pc")
	parent, parentPublic := bonusRedemptionTestKeys(t, pgp, "parent")
	for _, tt := range []struct {
		name      string
		bonus     any
		wantError string
	}{
		{name: "omitted"},
		{name: "configured", bonus: map[string]any{
			"pc_id": "family-pc", "pc_private_key_file": "pc.asc", "trusted_parent_key_files": []string{"parent.pub.asc"},
		}},
		{name: "missing PC ID", bonus: map[string]any{
			"pc_private_key_file": "pc.asc", "trusted_parent_key_files": []string{"parent.pub.asc"},
		}, wantError: "bonus.pc_id"},
		{name: "missing private key path", bonus: map[string]any{
			"pc_id": "family-pc", "trusted_parent_key_files": []string{"parent.pub.asc"},
		}, wantError: "bonus.pc_private_key_file"},
		{name: "missing parents", bonus: map[string]any{
			"pc_id": "family-pc", "pc_private_key_file": "pc.asc",
		}, wantError: "bonus.trusted_parent_key_files"},
		{name: "unreadable PC key", bonus: map[string]any{
			"pc_id": "family-pc", "pc_private_key_file": "missing.asc", "trusted_parent_key_files": []string{"parent.pub.asc"},
		}, wantError: "bonus.pc_private_key_file"},
		{name: "public PC key", bonus: map[string]any{
			"pc_id": "family-pc", "pc_private_key_file": "pc.pub.asc", "trusted_parent_key_files": []string{"parent.pub.asc"},
		}, wantError: "bonus.pc_private_key_file"},
		{name: "private parent key", bonus: map[string]any{
			"pc_id": "family-pc", "pc_private_key_file": "pc.asc", "trusted_parent_key_files": []string{"parent.asc"},
		}, wantError: "bonus.trusted_parent_key_files"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			for name, key := range map[string]*crypto.Key{
				"pc.asc": pc, "pc.pub.asc": pcPublic, "parent.asc": parent, "parent.pub.asc": parentPublic,
			} {
				armored, err := key.Armor()
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, name), []byte(armored), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			config := map[string]any{"children": []any{}}
			if tt.bonus != nil {
				config["bonus"] = tt.bonus
			}
			data, err := json.Marshal(config)
			if err != nil {
				t.Fatal(err)
			}
			configPath := filepath.Join(dir, "profiles.json")
			if err := os.WriteFile(configPath, data, 0o600); err != nil {
				t.Fatal(err)
			}
			pipeName := fmt.Sprintf(`\\.\pipe\go-screen-time-bonus-config-%d-%d`, os.Getpid(), time.Now().UnixNano())
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			ready := false
			err = RunWithReadiness(ctx, configPath, filepath.Join(dir, "usage.db"), pipeName, time.UTC, nil, func() {
				ready = true
				cancel()
			})
			if tt.wantError != "" {
				if ready || err == nil || !strings.Contains(err.Error(), tt.wantError) {
					t.Fatalf("ready = %t, error = %v, want configuration error naming %s", ready, err, tt.wantError)
				}
				return
			}
			if !ready || !errors.Is(err, context.Canceled) {
				t.Fatalf("ready = %t, error = %v, want successful startup followed by cancellation", ready, err)
			}
		})
	}
}

func bonusRedemptionTestKeys(t *testing.T, pgp *crypto.PGPHandle, name string) (*crypto.Key, *crypto.Key) {
	t.Helper()
	key, err := pgp.KeyGeneration().AddUserId(name, name+"@example.com").New().GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	public, err := key.ToPublic()
	if err != nil {
		t.Fatal(err)
	}
	return key, public
}
