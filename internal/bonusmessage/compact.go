package bonusmessage

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/ProtonMail/gopenpgp/v3/crypto"

	"github.com/ebe542/go-screen-time/internal/usage"
)

const (
	compactBonusVersion = 1
	compactBonusSize    = 77
)

func compactBonusID(scope, value string) [16]byte {
	hash := sha256.Sum256([]byte("go-screen-time/bonus/" + scope + "\x00" + value))
	return [16]byte(hash[:16])
}

// IssueCompactBonusMessage signs and encrypts a fixed-width bonus payload.
func IssueCompactBonusMessage(
	recipient, signer *crypto.Key,
	request BonusRequest,
	at time.Time,
) ([]byte, error) {
	if recipient == nil || signer == nil ||
		strings.TrimSpace(request.PCID) == "" || strings.TrimSpace(request.ChildID) == "" {
		return nil, errors.New("compact bonus requires keys, a target PC and a child account")
	}
	if request.Minutes <= 0 || request.Minutes > maxBonusMinutes {
		return nil, errors.New("invalid bonus duration")
	}
	if at.IsZero() || request.ExpiresAt.IsZero() || request.ExpiresAt.Unix() <= at.Unix() {
		return nil, errors.New("bonus deadline must follow issuance at second precision")
	}

	var payload [compactBonusSize]byte
	payload[0] = compactBonusVersion
	if _, err := rand.Read(payload[1:17]); err != nil {
		return nil, err
	}
	pc := compactBonusID("pc", request.PCID)
	child := compactBonusID("child", request.ChildID)
	copy(payload[17:33], pc[:])
	copy(payload[33:49], child[:])
	if request.AppID != "" {
		app := compactBonusID("app", request.AppID)
		copy(payload[49:65], app[:])
	}
	binary.BigEndian.PutUint32(payload[65:69], uint32(request.Minutes))
	binary.BigEndian.PutUint64(payload[69:77], uint64(request.ExpiresAt.Unix()))

	message, err := signAndEncryptBonusPayload(recipient, signer, payload[:], at)
	if err != nil {
		return nil, err
	}
	return message.Bytes(), nil
}

// VerifyCompactBonusMessage verifies and resolves a compact bonus grant.
func VerifyCompactBonusMessage(
	message []byte,
	decryptionKey *crypto.Key,
	trustedParents []*crypto.Key,
	pcID, childID string,
	appIDs []string,
	at time.Time,
) (usage.VerifiedBonusGrant, error) {
	if len(message) == 0 || len(message) > maxArmoredSize || decryptionKey == nil ||
		len(trustedParents) == 0 || pcID == "" || childID == "" || at.IsZero() {
		return usage.VerifiedBonusGrant{}, errors.New("invalid compact bonus verification context")
	}

	payload, err := decryptAndVerifyBonusPayload(message, crypto.Bytes, decryptionKey, trustedParents, at)
	if err != nil {
		return usage.VerifiedBonusGrant{}, err
	}
	if len(payload) != compactBonusSize || payload[0] != compactBonusVersion {
		return usage.VerifiedBonusGrant{}, errors.New("unsupported compact bonus payload")
	}

	pc := compactBonusID("pc", pcID)
	child := compactBonusID("child", childID)
	if !bytes.Equal(payload[17:33], pc[:]) || !bytes.Equal(payload[33:49], child[:]) {
		return usage.VerifiedBonusGrant{}, errors.New("bonus message is for a different PC or child")
	}

	minutes := int64(binary.BigEndian.Uint32(payload[65:69]))
	deadline := int64(binary.BigEndian.Uint64(payload[69:77]))
	if minutes <= 0 || minutes > maxBonusMinutes || !at.Before(time.Unix(deadline, 0)) {
		return usage.VerifiedBonusGrant{}, errors.New("invalid bonus duration or expired deadline")
	}

	appFingerprint := [16]byte(payload[49:65])
	var appID string
	if appFingerprint != ([16]byte{}) {
		for _, candidate := range appIDs {
			if candidate != "" && compactBonusID("app", candidate) == appFingerprint {
				if appID != "" && appID != candidate {
					return usage.VerifiedBonusGrant{}, errors.New("ambiguous app in bonus message")
				}
				appID = candidate
			}
		}
		if appID == "" {
			return usage.VerifiedBonusGrant{}, errors.New("unknown app in bonus message")
		}
	}

	return usage.VerifiedBonusGrant{
		ID:       hex.EncodeToString(payload[1:17]),
		ChildID:  childID,
		AppID:    appID,
		Duration: time.Duration(minutes) * time.Minute,
	}, nil
}
