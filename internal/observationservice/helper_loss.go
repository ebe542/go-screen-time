package observationservice

import (
	"time"

	"github.com/ebe542/go-screen-time/internal/control"
)

const helperLossCloseDelay = 5 * time.Second

type helperLossSession struct {
	sid       string
	sessionID string
}

type helperLossCloseRequest struct {
	lost control.ObservationConnection
	due  time.Time
}

type helperLossCloseSchedule struct {
	pending map[helperLossSession]helperLossCloseRequest
}

func (s *helperLossCloseSchedule) schedule(lost control.ObservationConnection, at time.Time) {
	key := helperLossSession{sid: lost.SID, sessionID: lost.SessionID}
	if _, exists := s.pending[key]; exists {
		return
	}
	if s.pending == nil {
		s.pending = make(map[helperLossSession]helperLossCloseRequest)
	}
	s.pending[key] = helperLossCloseRequest{
		lost: lost,
		due:  at.Add(helperLossCloseDelay),
	}
}

func (s *helperLossCloseSchedule) confirmRecovery(replacement control.ObservationConnection) {
	key := helperLossSession{sid: replacement.SID, sessionID: replacement.SessionID}
	if request, exists := s.pending[key]; exists && replacement.ID > request.lost.ID {
		delete(s.pending, key)
	}
}

func (s *helperLossCloseSchedule) takeDue(at time.Time) []control.ObservationConnection {
	var due []control.ObservationConnection
	for key, request := range s.pending {
		if !at.Before(request.due) {
			due = append(due, request.lost)
			delete(s.pending, key)
		}
	}
	return due
}

func (s *helperLossCloseSchedule) nextDeadline() time.Time {
	var next time.Time
	for _, request := range s.pending {
		if next.IsZero() || request.due.Before(next) {
			next = request.due
		}
	}
	return next
}
