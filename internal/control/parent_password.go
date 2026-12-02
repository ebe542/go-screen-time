package control

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/argon2"
)

const (
	parentPasswordMemory      = 19 * 1024
	parentPasswordIterations  = 2
	parentPasswordParallelism = 1
	parentPasswordSaltSize    = 16
	parentPasswordHashSize    = 32
)

func parentPasswordPrefix() string {
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$",
		argon2.Version, parentPasswordMemory, parentPasswordIterations, parentPasswordParallelism)
}

// HashParentPassword creates a salted Argon2id password verifier.
func HashParentPassword(password string) (string, error) {
	if password == "" {
		return "", errors.New("parent password must not be empty")
	}

	salt := make([]byte, parentPasswordSaltSize)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("generate parent password salt: %w", err)
	}

	hash := argon2.IDKey([]byte(password), salt,
		parentPasswordIterations, parentPasswordMemory, parentPasswordParallelism, parentPasswordHashSize)
	encoding := base64.RawStdEncoding
	return parentPasswordPrefix() + encoding.EncodeToString(salt) + "$" + encoding.EncodeToString(hash), nil
}

// NewParentPasswordVerifier validates an encoded verifier and returns a password check.
func NewParentPasswordVerifier(encoded string) (func(string) bool, error) {
	invalid := errors.New("invalid parent password verifier")
	fields, ok := strings.CutPrefix(encoded, parentPasswordPrefix())
	if !ok {
		return nil, invalid
	}

	encodedSalt, encodedHash, ok := strings.Cut(fields, "$")
	encoding := base64.RawStdEncoding.Strict()
	if !ok || len(encodedSalt) != encoding.EncodedLen(parentPasswordSaltSize) ||
		len(encodedHash) != encoding.EncodedLen(parentPasswordHashSize) {
		return nil, invalid
	}

	salt, err := encoding.DecodeString(encodedSalt)
	if err != nil || len(salt) != parentPasswordSaltSize {
		return nil, invalid
	}
	expected, err := encoding.DecodeString(encodedHash)
	if err != nil || len(expected) != parentPasswordHashSize {
		return nil, invalid
	}

	return func(password string) bool {
		if password == "" {
			return false
		}
		actual := argon2.IDKey([]byte(password), salt,
			parentPasswordIterations, parentPasswordMemory, parentPasswordParallelism, parentPasswordHashSize)
		return subtle.ConstantTimeCompare(actual, expected) == 1
	}, nil
}

// VerifyParentPassword checks a password against a supported Argon2id verifier.
func VerifyParentPassword(encoded, password string) bool {
	verify, err := NewParentPasswordVerifier(encoded)
	return err == nil && verify(password)
}
