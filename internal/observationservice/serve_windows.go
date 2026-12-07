// Package observationservice routes Windows helper observations to the controller.
package observationservice

import (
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
func ServeWithBonusRedemption(
	ctx context.Context,
	listener *observationpipe.Listener,
	intake *control.ObservationIntake,
	activeSession func() (string, error),
	now func() time.Time,
	report func(Report),
	redeem func(observationpipe.PeerIdentity, []byte, time.Time) error,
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

	registered := make(map[uint64]bool)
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
			event.reply <- pipeReply{decision: decision}
			if report != nil {
				report(Report{
					ConnectionID: event.connectionID,
					Observation:  observation,
					Decision:     decision.Access,
				})
			}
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
