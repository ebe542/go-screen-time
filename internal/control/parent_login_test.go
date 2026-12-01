package control

import (
	"testing"
	"time"
)

func TestParentLoginLocksOnlyTheFailingAccount(t *testing.T) {
	const first = "S-1-5-21-100-200-300-1001"
	const second = "S-1-5-21-100-200-300-1002"
	const password = "test parent password"
	start := time.Date(2026, time.November, 30, 12, 0, 0, 0, time.UTC)
	checks := 0
	login := NewParentLogin(NewParentAuthenticator([]string{first, second}, func(candidate string) bool {
		checks++
		return candidate == password
	}))

	for i := range 5 {
		if login.Authenticate(first, "wrong", start.Add(time.Duration(i)*time.Second)) {
			t.Fatalf("failed attempt %d was accepted", i+1)
		}
	}
	if checks != 5 {
		t.Fatalf("verifier called %d times before lockout, want 5", checks)
	}
	lockedAt := start.Add(4 * time.Second)
	if login.Authenticate(first, password, lockedAt.Add(59*time.Second)) || checks != 5 {
		t.Fatal("locked account reached the verifier or authenticated")
	}
	if !login.Authenticate(second, password, lockedAt.Add(59*time.Second)) {
		t.Fatal("separate parent account was locked")
	}
	if !login.Authenticate(first, password, lockedAt.Add(time.Minute)) {
		t.Fatal("account remained locked at the end of the waiting period")
	}
}

func TestParentLoginClearsFailuresAfterSuccess(t *testing.T) {
	const parent = "S-1-5-21-100-200-300-1001"
	const password = "test parent password"
	at := time.Date(2026, time.November, 30, 12, 0, 0, 0, time.UTC)
	login := NewParentLogin(NewParentAuthenticator([]string{parent}, func(candidate string) bool {
		return candidate == password
	}))

	for round := range 2 {
		for i := range 4 {
			if login.Authenticate(parent, "wrong", at) {
				t.Fatalf("round %d: failed attempt %d was accepted", round+1, i+1)
			}
		}
		if !login.Authenticate(parent, password, at) {
			t.Fatalf("round %d: correct password was rejected after four failures", round+1)
		}
	}
}
