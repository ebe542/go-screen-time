package observationpipe

import (
	"context"
	"errors"
	"io"
	"reflect"
	"testing"
	"time"

	"github.com/ebe542/go-screen-time/internal/control"
	"github.com/ebe542/go-screen-time/internal/managedapps"
)

func TestNamedPipeReturnsDecisionForEachObservation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sender, receiver := connectTestPipe(t, ctx)
	observation := testObservation(currentTestPeer(t))

	tests := []struct {
		name string
		want control.Decision
	}{
		{
			name: "advance warning",
			want: control.Decision{
				Access: managedapps.AccessAllowed,
				Warning: &control.Warning{
					Reason:    control.StopBudget,
					Remaining: 30 * time.Second,
					Threshold: 30 * time.Second,
				},
			},
		},
		{
			name: "blocked at limit",
			want: control.Decision{Access: managedapps.AccessBlocked},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := sender.Send(ctx, observation); err != nil {
				t.Fatalf("send observation: %v", err)
			}
			if _, _, err := receiver.Read(ctx); err != nil {
				t.Fatalf("read observation: %v", err)
			}
			if err := receiver.Reply(ctx, tt.want); err != nil {
				t.Fatalf("write access decision: %v", err)
			}

			got, err := sender.ReadDecision(ctx)
			if err != nil {
				t.Fatalf("read access decision: %v", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("decision = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestNamedPipeReportsDisconnectWhileWaitingForDecision(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sender, receiver := connectTestPipe(t, ctx)
	if err := sender.Send(ctx, testObservation(currentTestPeer(t))); err != nil {
		t.Fatalf("send observation: %v", err)
	}
	if _, _, err := receiver.Read(ctx); err != nil {
		t.Fatalf("read observation: %v", err)
	}
	if err := receiver.Close(); err != nil {
		t.Fatalf("close pipe receiver: %v", err)
	}

	got, err := sender.ReadDecision(ctx)
	if !errors.Is(err, io.EOF) || got != (control.Decision{}) {
		t.Errorf("read after disconnect = (%+v, %v), want zero decision and EOF", got, err)
	}
}

func TestNamedPipeTimesOutWhileWaitingForDecision(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sender, receiver := connectTestPipe(t, ctx)
	if err := sender.Send(ctx, testObservation(currentTestPeer(t))); err != nil {
		t.Fatalf("send observation: %v", err)
	}
	if _, _, err := receiver.Read(ctx); err != nil {
		t.Fatalf("read observation: %v", err)
	}

	waitCtx, stopWaiting := context.WithTimeout(ctx, 50*time.Millisecond)
	defer stopWaiting()

	got, err := sender.ReadDecision(waitCtx)
	if !errors.Is(err, context.DeadlineExceeded) || got != (control.Decision{}) {
		t.Errorf("read without reply = (%+v, %v), want zero decision and deadline exceeded", got, err)
	}
}
