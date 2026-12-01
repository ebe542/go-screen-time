package control

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParentPasswordVerifierRoundTrip(t *testing.T) {
	const password = "A parent password with spaces"
	first, err := HashParentPassword(password)
	if err != nil {
		t.Fatalf("hash parent password: %v", err)
	}
	second, err := HashParentPassword(password)
	if err != nil {
		t.Fatalf("hash parent password again: %v", err)
	}
	firstFields, secondFields := strings.Split(first, "$"), strings.Split(second, "$")
	if len(firstFields) != 6 || len(secondFields) != 6 || firstFields[1] != "argon2id" {
		t.Fatal("expected an encoded Argon2id verifier")
	}
	if firstFields[4] == "" || firstFields[4] == secondFields[4] || firstFields[5] == secondFields[5] {
		t.Fatal("repeated setup did not produce different salts and hashes")
	}

	path := filepath.Join(t.TempDir(), "verifier.txt")
	if err := os.WriteFile(path, []byte(first), 0o600); err != nil {
		t.Fatalf("store password verifier: %v", err)
	}
	loaded, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("load password verifier: %v", err)
	}
	if !VerifyParentPassword(string(loaded), password) || !VerifyParentPassword(second, password) {
		t.Error("correct password was rejected")
	}
	if VerifyParentPassword(string(loaded), "wrong password") {
		t.Error("wrong password was accepted")
	}
}

func TestVerifyParentPasswordRejectsInvalidEncoding(t *testing.T) {
	const password = "Another parent password"
	encoded, err := HashParentPassword(password)
	if err != nil {
		t.Fatalf("hash parent password: %v", err)
	}
	fields := strings.Split(encoded, "$")
	if len(fields) != 6 {
		t.Fatal("expected six Argon2id verifier fields")
	}
	for _, tt := range []struct {
		name  string
		field int
		value string
	}{
		{name: "wrong algorithm", field: 1, value: "argon2i"},
		{name: "unsupported version", field: 2, value: "v=16"},
		{name: "zero iterations", field: 3, value: "m=19456,t=0,p=1"},
		{name: "excessive memory", field: 3, value: "m=4294967296,t=2,p=1"},
		{name: "invalid salt encoding", field: 4, value: "!"},
		{name: "short salt", field: 4, value: "AA"},
		{name: "short hash", field: 5, value: "AA"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			invalid := append([]string(nil), fields...)
			invalid[tt.field] = tt.value
			if VerifyParentPassword(strings.Join(invalid, "$"), password) {
				t.Error("invalid verifier was accepted")
			}
		})
	}
	if VerifyParentPassword("", password) {
		t.Error("missing verifier was accepted")
	}
}
