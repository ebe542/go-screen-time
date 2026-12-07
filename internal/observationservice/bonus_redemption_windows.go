package observationservice

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ProtonMail/gopenpgp/v3/crypto"

	"github.com/ebe542/go-screen-time/internal/bonusmessage"
	"github.com/ebe542/go-screen-time/internal/control"
	"github.com/ebe542/go-screen-time/internal/observationpipe"
	"github.com/ebe542/go-screen-time/internal/usage"
)

type bonusRedemptionStore interface {
	RedeemBonusMessageAttempt(childID string, at time.Time, grant *usage.VerifiedBonusGrant) error
}

func newBonusRedemptionHandler(
	store bonusRedemptionStore,
	rules *control.ActiveChildRules,
	pcID string,
	pcKey *crypto.Key,
	trustedParents []*crypto.Key,
) func(observationpipe.PeerIdentity, []byte, time.Time) error {
	return func(peer observationpipe.PeerIdentity, message []byte, at time.Time) error {
		profile, ok := rules.Registry().Profile(peer.SID)
		if !ok {
			return errors.New("bonus redemption requires a configured child account")
		}

		appIDs := make([]string, 0, len(profile.Apps))
		for _, app := range profile.Apps {
			appIDs = append(appIDs, app.ID)
		}

		return bonusmessage.RedeemCompactBonusMessage(
			store, message, pcKey, trustedParents, pcID, peer.SID, appIDs, at,
		)
	}
}
func loadBonusKeys(config bonusConfig, configPath string) (*crypto.Key, []*crypto.Key, error) {
	if strings.TrimSpace(config.PCID) == "" || strings.TrimSpace(config.PCID) != config.PCID {
		return nil, nil, errors.New("bonus.pc_id requires a non-blank ID without surrounding whitespace")
	}
	if strings.TrimSpace(config.PCPrivateKeyFile) == "" {
		return nil, nil, errors.New("bonus.pc_private_key_file is required")
	}
	if len(config.TrustedParentKeyFiles) == 0 {
		return nil, nil, errors.New("bonus.trusted_parent_key_files requires at least one key")
	}

	pcKey, err := readBonusKey(configPath, config.PCPrivateKeyFile)
	if err != nil {
		return nil, nil, fmt.Errorf("bonus.pc_private_key_file: %w", err)
	}
	if !pcKey.IsPrivate() {
		return nil, nil, errors.New("bonus.pc_private_key_file requires a private key")
	}
	locked, err := pcKey.IsLocked()
	if err != nil {
		return nil, nil, fmt.Errorf("bonus.pc_private_key_file: %w", err)
	}
	if locked {
		return nil, nil, errors.New("bonus.pc_private_key_file requires a key the service can use without prompting")
	}

	parents := make([]*crypto.Key, 0, len(config.TrustedParentKeyFiles))
	for i, path := range config.TrustedParentKeyFiles {
		if strings.TrimSpace(path) == "" {
			return nil, nil, fmt.Errorf("bonus.trusted_parent_key_files[%d] requires a path", i)
		}
		key, err := readBonusKey(configPath, path)
		if err != nil {
			return nil, nil, fmt.Errorf("bonus.trusted_parent_key_files[%d]: %w", i, err)
		}
		if key.IsPrivate() {
			return nil, nil, fmt.Errorf("bonus.trusted_parent_key_files[%d] requires a public key", i)
		}
		parents = append(parents, key)
	}
	return pcKey, parents, nil
}

func readBonusKey(configPath, keyPath string) (*crypto.Key, error) {
	if !filepath.IsAbs(keyPath) {
		keyPath = filepath.Join(filepath.Dir(configPath), keyPath)
	}
	data, err := os.ReadFile(keyPath)
	if err != nil {
		return nil, err
	}
	return crypto.NewKeyFromArmored(string(data))
}
