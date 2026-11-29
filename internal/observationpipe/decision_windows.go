package observationpipe

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/ebe542/go-screen-time/internal/control"
)

// Reply sends the decision for the observation just read.
func (r *Receiver) Reply(ctx context.Context, decision control.Decision) error {
	return writeFrame(ctx, r.conn, decision)
}

// ReadDecision waits for the reply to the observation just sent.
func (s *Sender) ReadDecision(ctx context.Context) (control.Decision, error) {
	payload, err := readFrame(ctx, s.conn)
	if err != nil {
		return control.Decision{}, err
	}

	var decision control.Decision
	if err := json.Unmarshal(payload, &decision); err != nil {
		return control.Decision{}, fmt.Errorf("decode access decision: %w", err)
	}
	return decision, nil
}
