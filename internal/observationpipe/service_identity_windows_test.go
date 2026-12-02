package observationpipe

import (
	"errors"
	"testing"
)

func TestVerifyServiceServer(t *testing.T) {
	const expectedPID uint32 = 100
	queryErr := errors.New("query Windows identity failed")
	tests := []struct {
		name    string
		pipePID uint32
		pipeErr error
		svcPID  uint32
		running bool
		svcErr  error
		wantOK  bool
	}{
		{name: "matching running service", pipePID: expectedPID, svcPID: expectedPID, running: true, wantOK: true},
		{name: "different process", pipePID: expectedPID + 1, svcPID: expectedPID, running: true},
		{name: "service stopped with matching PID", pipePID: expectedPID, svcPID: expectedPID},
		{name: "missing process IDs", running: true},
		{name: "pipe query failed", pipePID: expectedPID, pipeErr: queryErr, svcPID: expectedPID, running: true},
		{name: "service query failed", pipePID: expectedPID, svcPID: expectedPID, running: true, svcErr: queryErr},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := verifyServiceServer(
				func() (uint32, error) { return tt.pipePID, tt.pipeErr },
				func() (uint32, bool, error) { return tt.svcPID, tt.running, tt.svcErr },
			)
			if (err == nil) != tt.wantOK {
				t.Fatalf("verifyServiceServer() error = %v, want success = %t", err, tt.wantOK)
			}
		})
	}
}
