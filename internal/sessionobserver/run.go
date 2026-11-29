package sessionobserver

import (
	"context"

	"github.com/ebe542/go-screen-time/internal/tracking"
)

// RunMonitor delivers observations in event order until the event stream
// closes, the context is cancelled, or the receiver returns an error.
func RunMonitor(
	ctx context.Context,
	monitor *Monitor,
	events <-chan MonitorEvent,
	emit func(tracking.Observation, error) error,
) error {
	return RunMonitorWithTarget(ctx, monitor, events,
		func(observation tracking.Observation, _ WindowTarget, err error) error {
			return emit(observation, err)
		},
	)
}

func RunMonitorWithTarget(
	ctx context.Context,
	monitor *Monitor,
	events <-chan MonitorEvent,
	emit func(tracking.Observation, WindowTarget, error) error,
) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case event, ok := <-events:
			if err := ctx.Err(); err != nil {
				return err
			}
			if !ok {
				return nil
			}

			observation, target, shouldEmit, readErr := monitor.handleWithTarget(event)
			if shouldEmit {
				if err := emit(observation, target, readErr); err != nil {
					return err
				}
			}
		}
	}
}
