// Package observationpipe transports foreground observations over a local Windows pipe.
package observationpipe

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"

	"github.com/ebe542/go-screen-time/internal/tracking"
)

const (
	localPipePrefix = `\\.\pipe\`
	maxFrameSize    = 64 * 1024

	// Interactive users can read and write data without creating pipe instances.
	pipeSecurity = "D:P(A;;GA;;;SY)(A;;GA;;;BA)(A;;GA;;;OW)(A;;GR;;;IU)(A;;0x2;;;IU)"
)

// PeerIdentity contains the account and session reported by Windows.
type PeerIdentity struct {
	SID       string
	SessionID string
}

// Listener accepts local helper connections.
type Listener struct {
	listener net.Listener
}

// Sender writes observations to the service.
type Sender struct {
	conn net.Conn
}

// Receiver reads and authenticates observations from one helper.
type Receiver struct {
	conn net.Conn
}

// Listen creates a local observation pipe.
func Listen(name string) (*Listener, error) {
	return listenWithSecurity(name, pipeSecurity)
}

func listenWithSecurity(name, security string) (*Listener, error) {
	if err := ValidateLocalPipeName(name); err != nil {
		return nil, err
	}
	listener, err := winio.ListenPipe(name, &winio.PipeConfig{
		SecurityDescriptor: security,
		InputBufferSize:    maxFrameSize + 4,
		OutputBufferSize:   maxFrameSize + 4,
	})
	if err != nil {
		return nil, err
	}
	return &Listener{listener: listener}, nil
}

// ListenParent creates a local pipe for the configured parent accounts.
func ListenParent(name string, allowedSIDs []string) (*Listener, error) {
	security, err := parentPipeSecurity(allowedSIDs)
	if err != nil {
		return nil, err
	}
	return listenWithSecurity(name, security)
}

func parentPipeSecurity(allowedSIDs []string) (string, error) {
	if len(allowedSIDs) == 0 {
		return "", errors.New("parent pipe requires at least one account SID")
	}

	var security strings.Builder
	security.WriteString("D:P(A;;GA;;;SY)(A;;GA;;;OW)")
	for i, configured := range allowedSIDs {
		sid, err := windows.StringToSid(configured)
		if err != nil || sid.String() != configured {
			return "", fmt.Errorf("invalid canonical SID for parent account %d", i+1)
		}
		fmt.Fprintf(&security, "(A;;GR;;;%s)(A;;0x2;;;%s)", sid, sid)
	}
	return security.String(), nil
}

// Accept waits for one connection. Cancelling ctx closes the listener.
func (l *Listener) Accept(ctx context.Context) (*Receiver, error) {
	finished := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(finished)
		_ = l.Close()
	})

	conn, err := l.listener.Accept()
	if !stop() {
		if err != nil {
			select {
			case <-finished:
			default:
				// A failed accept can leave go-winio listening after it has
				// consumed the cancellation callback's close signal.
				_ = l.Close()
			}
		}
		<-finished
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		if conn != nil {
			_ = conn.Close()
		}
		return nil, ctxErr
	}
	if err != nil {
		return nil, err
	}
	return &Receiver{conn: conn}, nil
}

func (l *Listener) Close() error { return l.listener.Close() }

// Dial connects to a local pipe and allows the peer to identify the caller.
func Dial(ctx context.Context, name string) (*Sender, error) {
	if err := ValidateLocalPipeName(name); err != nil {
		return nil, err
	}
	conn, err := winio.DialPipeAccessImpLevel(
		ctx,
		name,
		windows.GENERIC_READ|windows.FILE_WRITE_DATA,
		winio.PipeImpLevelIdentification,
	)
	if err != nil {
		return nil, err
	}
	return &Sender{conn: conn}, nil
}

func (s *Sender) Close() error { return s.conn.Close() }

func (r *Receiver) Close() error { return r.conn.Close() }

// ValidateLocalPipeName checks that name identifies a local Windows named pipe.
func ValidateLocalPipeName(name string) error {
	if len(name) <= len(localPipePrefix) ||
		!strings.HasPrefix(strings.ToLower(name), localPipePrefix) {
		return errors.New("observation pipe requires a local Windows pipe name")
	}
	return nil
}

// Send writes one complete observation frame.
func (s *Sender) Send(ctx context.Context, observation tracking.Observation) error {
	return writeFrame(ctx, s.conn, observation)
}

func writeFrame(ctx context.Context, conn net.Conn, value any) error {
	payload, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if len(payload) > maxFrameSize {
		return errors.New("pipe frame is too large")
	}

	frame := make([]byte, 4+len(payload))
	binary.LittleEndian.PutUint32(frame[:4], uint32(len(payload)))
	copy(frame[4:], payload)

	return withPipeDeadline(ctx, conn.SetWriteDeadline, func() error {
		n, err := conn.Write(frame)
		if err == nil && n != len(frame) {
			return io.ErrShortWrite
		}
		return err
	})
}

func readFrame(ctx context.Context, conn net.Conn) ([]byte, error) {
	var payload []byte
	err := withPipeDeadline(ctx, conn.SetReadDeadline, func() error {
		var header [4]byte
		if _, err := io.ReadFull(conn, header[:]); err != nil {
			return err
		}

		size := binary.LittleEndian.Uint32(header[:])
		if size == 0 || size > maxFrameSize {
			return errors.New("invalid pipe frame size")
		}

		payload = make([]byte, size)
		_, err := io.ReadFull(conn, payload)
		if errors.Is(err, io.EOF) {
			return io.ErrUnexpectedEOF
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return payload, nil
}

// HelperRequest contains one foreground observation or one bonus message.
type HelperRequest struct {
	Observation *tracking.Observation
	Bonus       []byte
}

const bonusRequestKind = "redeem_bonus"

type bonusRequestFrame struct {
	Kind  string `json:"kind"`
	Bonus []byte `json:"bonus"`
}

type bonusReplyFrame struct {
	Accepted *bool `json:"accepted"`
}

// SendBonus writes the contents of a bonus file to the service.
func (s *Sender) SendBonus(ctx context.Context, message []byte) error {
	if len(message) == 0 {
		return errors.New("empty bonus message")
	}
	return writeFrame(ctx, s.conn, bonusRequestFrame{
		Kind:  bonusRequestKind,
		Bonus: message,
	})
}

// ReadRequest reads a helper request and authenticates its Windows peer.
func (r *Receiver) ReadRequest(ctx context.Context) (PeerIdentity, HelperRequest, error) {
	payload, err := readFrame(ctx, r.conn)
	if err != nil {
		return PeerIdentity{}, HelperRequest{}, err
	}

	handle, ok := r.conn.(interface{ Fd() uintptr })
	if !ok {
		return PeerIdentity{}, HelperRequest{}, errors.New("pipe handle unavailable")
	}
	peer, err := readPipePeer(windows.Handle(handle.Fd()))
	if err != nil {
		return PeerIdentity{}, HelperRequest{}, err
	}

	var header struct {
		Kind string `json:"kind"`
	}
	if err := json.Unmarshal(payload, &header); err != nil {
		return PeerIdentity{}, HelperRequest{}, fmt.Errorf("decode helper request: %w", err)
	}

	switch header.Kind {
	case bonusRequestKind:
		var frame bonusRequestFrame
		if err := json.Unmarshal(payload, &frame); err != nil {
			return PeerIdentity{}, HelperRequest{}, fmt.Errorf("decode bonus request: %w", err)
		}
		if len(frame.Bonus) == 0 {
			return PeerIdentity{}, HelperRequest{}, errors.New("empty bonus message")
		}
		return peer, HelperRequest{Bonus: frame.Bonus}, nil

	case "":
		var observation tracking.Observation
		if err := json.Unmarshal(payload, &observation); err != nil {
			return PeerIdentity{}, HelperRequest{}, fmt.Errorf("decode observation: %w", err)
		}
		if observation.SID != peer.SID || observation.SessionID != peer.SessionID {
			return PeerIdentity{}, HelperRequest{}, errors.New("observation identity does not match Windows peer")
		}
		return peer, HelperRequest{Observation: &observation}, nil

	default:
		return PeerIdentity{}, HelperRequest{}, errors.New("unknown helper request kind")
	}
}

// Read returns an observation and its Windows-authenticated identity.
// A read error ends the stream and the caller should close the receiver.
func (r *Receiver) Read(ctx context.Context) (PeerIdentity, tracking.Observation, error) {
	peer, request, err := r.ReadRequest(ctx)
	if err != nil {
		return PeerIdentity{}, tracking.Observation{}, err
	}
	if request.Observation == nil {
		return PeerIdentity{}, tracking.Observation{}, errors.New("expected an observation request")
	}
	return peer, *request.Observation, nil
}

// ReplyBonus reports whether the service redeemed the bonus message.
func (r *Receiver) ReplyBonus(ctx context.Context, accepted bool) error {
	return writeFrame(ctx, r.conn, bonusReplyFrame{Accepted: &accepted})
}

// ReadBonusResult reads the service response to a bonus request.
func (s *Sender) ReadBonusResult(ctx context.Context) (bool, error) {
	payload, err := readFrame(ctx, s.conn)
	if err != nil {
		return false, err
	}
	var reply bonusReplyFrame
	if err := json.Unmarshal(payload, &reply); err != nil {
		return false, fmt.Errorf("decode bonus reply: %w", err)
	}
	if reply.Accepted == nil {
		return false, errors.New("bonus reply is missing its result")
	}
	return *reply.Accepted, nil
}

func withPipeDeadline(
	ctx context.Context,
	setDeadline func(time.Time) error,
	run func() error,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	deadline, _ := ctx.Deadline()
	if err := setDeadline(deadline); err != nil {
		return err
	}

	finished := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(finished)
		_ = setDeadline(time.Now())
	})
	defer func() {
		if !stop() {
			<-finished
		}
		_ = setDeadline(time.Time{})
	}()

	err := run()
	if err == nil {
		return nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}

	var timeout net.Error
	if !deadline.IsZero() && !time.Now().Before(deadline) &&
		errors.As(err, &timeout) && timeout.Timeout() {
		return context.DeadlineExceeded
	}
	return err
}
func launchPolicyPipeSecurity(serviceSID string) (string, error) {
	sid, err := windows.StringToSid(serviceSID)
	if err != nil || sid.String() != serviceSID {
		return "", errors.New("launch policy pipe requires a canonical service SID")
	}

	const servicePrefix = "S-1-5-80-"
	parts, ok := strings.CutPrefix(serviceSID, servicePrefix)
	if !ok || len(strings.Split(parts, "-")) != 5 {
		return "", errors.New("launch policy pipe requires the SID of an individual service")
	}

	return "D:P(D;;GA;;;NU)(A;;GA;;;SY)" +
		"(A;;GR;;;" + serviceSID + ")" +
		"(A;;0x2;;;" + serviceSID + ")", nil
}
