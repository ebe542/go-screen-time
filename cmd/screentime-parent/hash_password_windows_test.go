package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/ebe542/go-screen-time/internal/control"
)

func TestRunHashPassword(t *testing.T) {
	const password = " parent test password "
	for _, tt := range []struct {
		name    string
		answers []string
		wantErr bool
	}{
		{name: "matching passwords", answers: []string{password, password}},
		{name: "empty password", answers: []string{""}, wantErr: true},
		{name: "different passwords", answers: []string{password, "different"}, wantErr: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var output bytes.Buffer
			calls := 0
			err := runHashPassword(&output, func(prompt string) (string, error) {
				if calls >= len(tt.answers) || prompt == "" {
					t.Fatalf("unexpected password prompt %d: %q", calls+1, prompt)
				}
				answer := tt.answers[calls]
				calls++
				return answer, nil
			})
			if (err != nil) != tt.wantErr || calls != len(tt.answers) {
				t.Fatalf("error = %v, prompts = %d, want error = %t and %d prompts", err, calls, tt.wantErr, len(tt.answers))
			}
			if tt.wantErr {
				if output.Len() != 0 {
					t.Error("failed setup printed a password verifier")
				}
				return
			}
			verifier := strings.TrimSuffix(output.String(), "\n")
			if !control.VerifyParentPassword(verifier, password) {
				t.Error("output was not a valid verifier for the exact password")
			}
		})
	}
}
