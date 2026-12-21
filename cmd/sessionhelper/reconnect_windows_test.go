package main

import (
	"context"
	"errors"
	"io"
	"slices"
	"testing"
	"time"
)

type testObservationSender struct {
	onClose func()
}

func (s *testObservationSender) Close() error {
	s.onClose()
	return nil
}

func TestRunObservationPipeClosesSenderBeforeReconnect(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	var events []string
	first := &testObservationSender{onClose: func() { events = append(events, "close first") }}
	second := &testObservationSender{onClose: func() { events = append(events, "close second") }}
	dials := 0
	permanent := errors.New("foreground monitor could not restart")
	err := runObservationPipe(ctx, time.Millisecond,
		func(context.Context) (*testObservationSender, error) {
			dials++
			switch dials {
			case 1:
				events = append(events, "pipe unavailable")
				return nil, errors.New("observation pipe unavailable")
			case 2:
				events = append(events, "dial first")
				return first, nil
			case 3:
				events = append(events, "dial second")
				return second, nil
			default:
				t.Fatalf("unexpected dial %d", dials)
				return nil, nil
			}
		},
		func(_ context.Context, sender *testObservationSender) (bool, error) {
			switch sender {
			case first:
				events = append(events, "observe first")
				return true, io.EOF
			case second:
				events = append(events, "observe second")
				return false, permanent
			default:
				t.Fatal("monitor received an unexpected sender")
				return false, nil
			}
		},
	)
	want := []string{"pipe unavailable", "dial first", "observe first", "close first", "dial second", "observe second", "close second"}
	if !errors.Is(err, permanent) || !slices.Equal(events, want) {
		t.Fatalf("events = %v, error = %v, want %v and the monitor error", events, err, want)
	}
}

func TestRunObservationReconnectLoopRetriesUnavailableAndClosedPipe(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	unavailable := errors.New("observation pipe is not available yet")
	attempts := 0
	err := runObservationReconnectLoop(ctx, time.Millisecond, func(attemptCtx context.Context) (bool, error) {
		attempts++
		switch attempts {
		case 1:
			return true, unavailable
		case 2:
			return true, io.EOF
		case 3:
			cancel()
			return false, attemptCtx.Err()
		default:
			t.Fatalf("unexpected connection attempt %d", attempts)
			return false, nil
		}
	})
	if !errors.Is(err, context.Canceled) || attempts != 3 {
		t.Fatalf("attempts = %d, error = %v, want three attempts and cancellation", attempts, err)
	}
}

func TestRunObservationReconnectLoopStopsDuringRetryWait(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	firstAttempt := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- runObservationReconnectLoop(ctx, time.Hour, func(context.Context) (bool, error) {
			select {
			case <-firstAttempt:
				return false, errors.New("unexpected retry")
			default:
				close(firstAttempt)
				return true, io.EOF
			}
		})
	}()
	select {
	case <-firstAttempt:
		cancel()
	case <-time.After(2 * time.Second):
		t.Fatal("first connection attempt did not start")
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("retry wait returned %v, want cancellation", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("retry wait did not stop after cancellation")
	}
}

func TestRunObservationReconnectLoopReturnsPermanentError(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	permanent := errors.New("foreground monitor could not start")
	attempts := 0
	err := runObservationReconnectLoop(ctx, time.Millisecond, func(context.Context) (bool, error) {
		attempts++
		return false, permanent
	})
	if !errors.Is(err, permanent) || attempts != 1 {
		t.Fatalf("attempts = %d, error = %v, want one attempt and the permanent error", attempts, err)
	}
}
