// Package observationservice routes Windows helper observations to the controller.
package observationservice

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/ebe542/go-screen-time/internal/control"
	"github.com/ebe542/go-screen-time/internal/managedapps"
	"github.com/ebe542/go-screen-time/internal/observationpipe"
	"github.com/ebe542/go-screen-time/internal/tracking"
)

// Report describes the result of processing one pipe event.
type Report struct {
	ConnectionID uint64
	Observation  tracking.Observation
	Decision     managedapps.AccessDecision
	Disconnected bool
	Err          error
}

type pipeEvent struct {
	connectionID uint64
	peer         observationpipe.PeerIdentity
	request      observationpipe.HelperRequest
	reply        chan pipeReply
	err          error
}

type pipeReply struct {
	decision control.Decision
	accepted bool
}

func Serve(
	ctx context.Context,
	listener *observationpipe.Listener,
	intake *control.ObservationIntake,
	activeSession func() (string, error),
	now func() time.Time,
	report func(Report),
) error {
	return ServeWithBonusRedemption(ctx, listener, intake, activeSession, now, report, nil)
}

// ServeWithBonusRedemption handles observations and optional bonus requests.
func serveWithLaunchPolicy(
	ctx context.Context,
	listener *observationpipe.Listener,
	intake *control.ObservationIntake,
	activeSession func() (string, error),
	now func() time.Time,
	report func(Report),
	redeem func(observationpipe.PeerIdentity, []byte, time.Time) error,
	updater *launchPolicyUpdater,
	ticks <-chan time.Time,
) error {
	return serveWithLaunchPolicyAndHelperLoss(
		ctx, listener, intake, activeSession, now, report, redeem, updater, ticks, nil, nil, nil,
	)
}

func ServeWithBonusRedemption(
	ctx context.Context,
	listener *observationpipe.Listener,
	intake *control.ObservationIntake,
	activeSession func() (string, error),
	now func() time.Time,
	report func(Report),
	redeem func(observationpipe.PeerIdentity, []byte, time.Time) error,
) error {
	return serveWithLaunchPolicy(ctx, listener, intake, activeSession, now, report, redeem, nil, nil)
}

func serveWithLaunchPolicyAndHelperLoss(
	ctx context.Context,
	listener *observationpipe.Listener,
	intake *control.ObservationIntake,
	activeSession func() (string, error),
	now func() time.Time,
	report func(Report),
	redeem func(observationpipe.PeerIdentity, []byte, time.Time) error,
	updater *launchPolicyUpdater,
	ticks <-chan time.Time,
	requestClose func(context.Context, control.ObservationConnection) error,
	startCloseTimer func(time.Duration) (<-chan time.Time, func()),
	requestRestart func(context.Context, control.ObservationConnection) error,
) error {
	runCtx, cancel := context.WithCancel(ctx)
	var workers sync.WaitGroup
	defer func() {
		cancel()
		workers.Wait()
	}()

	events := make(chan pipeEvent)
	listenerErrors := make(chan error, 1)

	workers.Go(func() {
		var nextID uint64
		for {
			receiver, err := listener.Accept(runCtx)
			if err != nil {
				listenerErrors <- err
				return
			}

			nextID++
			id := nextID
			workers.Go(func() {
				readHelper(runCtx, receiver, id, events)
			})
		}
	})

	var pendingPolicy chan []byte
	var importErrors chan error
	if updater == nil {
		ticks = nil
	} else {
		pendingPolicy = make(chan []byte, 1)
		importErrors = make(chan error)

		initial, err := updater.buildPolicy(now())
		if err != nil {
			if report != nil {
				report(Report{Err: err})
			}
		} else {
			pendingPolicy <- bytes.Clone(initial)
		}
		workers.Go(func() {
			for {
				select {
				case <-runCtx.Done():
					return
				case data := <-pendingPolicy:
					if err := updater.applyPolicy(runCtx, data); err != nil {
						select {
						case importErrors <- err:
						case <-runCtx.Done():
							return
						}
					}
				}
			}
		})
	}

	var closeSchedule helperLossCloseSchedule
	helperActionErrors := make(chan error)

	if startCloseTimer == nil {
		startCloseTimer = func(delay time.Duration) (<-chan time.Time, func()) {
			timer := time.NewTimer(delay)
			return timer.C, func() { timer.Stop() }
		}
	}

	var closeTimer <-chan time.Time
	var stopCloseTimer func()
	var closeDeadline time.Time

	clearCloseTimer := func() {
		if stopCloseTimer != nil {
			stopCloseTimer()
		}
		closeTimer = nil
		stopCloseTimer = nil
		closeDeadline = time.Time{}
	}
	defer clearCloseTimer()

	syncCloseTimer := func(at time.Time) {
		next := closeSchedule.nextDeadline()
		if next.Equal(closeDeadline) {
			return
		}

		clearCloseTimer()
		if !next.IsZero() {
			closeDeadline = next
			closeTimer, stopCloseTimer = startCloseTimer(next.Sub(at))
		}
	}

	registered := make(map[uint64]bool)
	queueLaunchPolicy := func(at time.Time) {
		data, err := updater.buildPolicy(at)
		if err != nil {
			if report != nil {
				report(Report{Err: err})
			}
			return
		}

		// Keep only the newest policy waiting behind an in-flight import.
		select {
		case <-pendingPolicy:
		default:
		}
		pendingPolicy <- bytes.Clone(data)
	}

	refreshAfterMonitoringChange := func(previousSID string, at time.Time) {
		if updater != nil && updater.followsMonitoring &&
			intake.MonitoredChildSID() != previousSID {
			queueLaunchPolicy(at)
		}
	}
	for {
		select {
		case <-runCtx.Done():
			return runCtx.Err()
		case err := <-listenerErrors:
			if runCtx.Err() != nil {
				return runCtx.Err()
			}
			return fmt.Errorf("accept observation connection: %w", err)
		case event := <-events:
			if err := runCtx.Err(); err != nil {
				return err
			}
			at := now()
			if event.request.Bonus != nil {
				accepted := redeem != nil && redeem(event.peer, event.request.Bonus, at) == nil
				event.reply <- pipeReply{accepted: accepted}
				continue
			}
			previous := intake.MonitoredConnection()
			sessionID, err := activeSession()
			if err != nil {
				return fmt.Errorf("read active console session: %w", err)
			}
			if err := intake.SetActiveSession(sessionID, at); err != nil {
				return fmt.Errorf("select active console session: %w", err)
			}

			if event.err != nil {
				if err := intake.Disconnect(event.connectionID, at); err != nil {
					return fmt.Errorf("disconnect observation helper: %w", err)
				}
				delete(registered, event.connectionID)
				if requestClose != nil && previous.ID == event.connectionID {
					closeSchedule.schedule(previous, at)
					syncCloseTimer(at)
				}

				if requestRestart != nil && previous.ID != 0 && previous.ID == event.connectionID {
					workers.Go(func() {
						if err := requestRestart(runCtx, previous); err != nil {
							select {
							case helperActionErrors <- fmt.Errorf("restart session helper: %w", err):
							case <-runCtx.Done():
							}
						}
					})
				}

				refreshAfterMonitoringChange(previous.SID, at)

				result := Report{ConnectionID: event.connectionID, Disconnected: true}
				if !errors.Is(event.err, io.EOF) {
					result.Err = event.err
				}
				if report != nil {
					report(result)
				}
				continue
			}

			if !registered[event.connectionID] {
				connection := control.ObservationConnection{
					ID:        event.connectionID,
					SessionID: event.peer.SessionID,
					SID:       event.peer.SID,
				}
				if err := intake.Connect(connection, at); err != nil {
					return fmt.Errorf("register observation helper: %w", err)
				}
				registered[event.connectionID] = true
			}

			observation := *event.request.Observation
			observation.At = at
			decision, err := intake.AcceptWithWarning(event.connectionID, observation)
			if err != nil {
				return fmt.Errorf("process foreground observation: %w", err)
			}
			refreshAfterMonitoringChange(previous.SID, at)

			if current := intake.MonitoredConnection(); current.ID == event.connectionID {
				closeSchedule.confirmRecovery(current)
				syncCloseTimer(at)
			}
			event.reply <- pipeReply{decision: decision}
			if report != nil {
				report(Report{
					ConnectionID: event.connectionID,
					Observation:  observation,
					Decision:     decision.Access,
				})
			}
		case err := <-importErrors:
			if report != nil {
				report(Report{Err: err})
			}
		case _, ok := <-ticks:
			if !ok {
				ticks = nil
				continue
			}
			at := now()
			if updater.followsMonitoring {
				sessionID, err := activeSession()
				if err != nil {
					if report != nil {
						report(Report{Err: fmt.Errorf("read active console session: %w", err)})
					}
					sessionID = ""
				}
				if err := intake.SetActiveSession(sessionID, at); err != nil {
					return fmt.Errorf("select active console session: %w", err)
				}
			}
			queueLaunchPolicy(at)
		case err := <-helperActionErrors:
			if report != nil {
				report(Report{Err: err})
			}
		case <-closeTimer:
			clearCloseTimer()
			at := now()
			for _, lost := range closeSchedule.takeDue(at) {
				workers.Go(func() {
					if err := requestClose(runCtx, lost); err != nil {
						select {
						case helperActionErrors <- fmt.Errorf("close timed apps after helper loss: %w", err):
						case <-runCtx.Done():
						}
					}
				})
			}
			syncCloseTimer(at)
		}
	}
}

func readHelper(
	ctx context.Context,
	receiver *observationpipe.Receiver,
	id uint64,
	events chan<- pipeEvent,
) {
	defer receiver.Close()

	var firstPeer observationpipe.PeerIdentity
	for {
		peer, request, err := receiver.ReadRequest(ctx)
		if err == nil {
			if firstPeer == (observationpipe.PeerIdentity{}) {
				firstPeer = peer
			} else if peer != firstPeer {
				err = errors.New("windows identity changed on an existing observation connection")
			}
		}
		if err != nil {
			sendPipeEvent(ctx, events, pipeEvent{connectionID: id, err: err})
			return
		}

		reply := make(chan pipeReply, 1)
		if !sendPipeEvent(ctx, events, pipeEvent{
			connectionID: id,
			peer:         peer,
			request:      request,
			reply:        reply,
		}) {
			return
		}

		var result pipeReply
		select {
		case <-ctx.Done():
			return
		case result = <-reply:
		}

		writeCtx, cancelWrite := context.WithTimeout(ctx, 5*time.Second)
		if request.Bonus != nil {
			err = receiver.ReplyBonus(writeCtx, result.accepted)
		} else {
			err = receiver.Reply(writeCtx, result.decision)
		}
		cancelWrite()

		if err != nil {
			sendPipeEvent(ctx, events, pipeEvent{connectionID: id, err: err})
			return
		}
	}
}

func sendPipeEvent(ctx context.Context, events chan<- pipeEvent, event pipeEvent) bool {
	select {
	case <-ctx.Done():
		return false
	case events <- event:
		return true
	}
}
