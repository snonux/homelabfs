package admin

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"time"
	"unicode/utf8"

	"git.buetow.org/homelabfs/internal/sockpath"
)

// Serving the accept-loss operations (W2; docs/spec/Takeover.md,
// "Accept-loss command"). Off by default: only a server whose Config.Loss
// is set dispatches the loss operation names to it, and only that server
// reads frames above the admin1.0 bound. The hook owns authorization, the
// audit events (requested before, applied or rejected after) and every
// check; internal/recovery/loss.Command is the implementation. The server
// adds the kernel-observed peer and serializes the Recovery-level ones
// like controls. Nothing calls the hook but a peer's request.

// maxLossFrame bounds one loss request or response frame: a 4 MiB
// document in base64 plus the JSON around it.
const maxLossFrame = 6 << 20

// LossReply is the answer of a served loss operation. Evidence is the
// canonical report (recovery-evidence), Approval the token (loss-approve),
// Reached the highest completed step (loss-status, accept-loss,
// loss-resume), Hold a machine hold, Serving true once L7 is installed and
// Uncertain true when the completion event could not be written.
type LossReply struct {
	Evidence  []byte  `json:"evidence,omitempty"`
	Approval  []byte  `json:"approval,omitempty"`
	Reached   *string `json:"reached,omitempty"`
	Hold      string  `json:"hold,omitempty"`
	Serving   bool    `json:"serving,omitempty"`
	Uncertain bool    `json:"uncertain,omitempty"`
}

// LossHandler answers one loss request from a kernel-observed peer. A
// non-nil error is the response error; the reply is returned with it.
type LossHandler func(context.Context, Peer, LossRequest) (LossReply, error)

// serveLoss answers raw when it names a loss operation and the hook is set;
// ok is false otherwise and the admin1.0 path decodes raw.
func (s *Server) serveLoss(ctx context.Context, peer Peer, raw []byte) (Response, bool) {
	var head struct {
		Operation string `json:"operation"`
	}
	if s.config.Loss == nil || json.Unmarshal(raw, &head) != nil {
		return Response{}, false
	}
	if _, known := LossOperationLevel(head.Operation); !known {
		return Response{}, false
	}
	response := Response{Version: protocolVersion}
	r, err := DecodeLossRequest(raw)
	if err != nil {
		response.Error = "invalid request"
		return response, true
	}
	if level, _ := LossOperationLevel(r.Operation); level != Read {
		s.control.Lock()
		defer s.control.Unlock()
	}
	reply, err := s.config.Loss(ctx, peer, r)
	response.Loss = &reply
	if err != nil {
		response.Error = err.Error()
	}
	return response, true
}

// CallLoss sends one loss request to the private socket after the same
// server checks as Call. The reply is returned with a response error.
func CallLoss(ctx context.Context, path string, request LossRequest) (LossReply, error) {
	frame, err := EncodeLossRequest(request)
	if err != nil {
		return LossReply{}, err
	}
	c, err := dialPrivate(ctx, path, 0)
	if err != nil {
		return LossReply{}, err
	}
	defer func() { _ = c.Close() }()
	if err := exchangeDeadline(ctx, c); err != nil {
		return LossReply{}, err
	}
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	if _, err := c.Write(append(frame, '\n')); err != nil {
		return LossReply{}, err
	}
	raw, err := readFrameLimit(c, maxLossFrame)
	if err != nil {
		return LossReply{}, err
	}
	var response Response
	if err := json.Unmarshal(raw, &response); err != nil {
		return LossReply{}, err
	}
	if response.Version != protocolVersion {
		return LossReply{}, fmt.Errorf("unsupported admin response")
	}
	var reply LossReply
	if response.Loss != nil {
		reply = *response.Loss
	}
	if response.Error != "" {
		return reply, errors.New(response.Error)
	}
	return reply, nil
}

// dialPrivate connects to a private admin socket and checks the server's
// kernel UID, and its PID when expectedPID is set.
func dialPrivate(ctx context.Context, path string, expectedPID int) (*net.UnixConn, error) {
	if err := sockpath.Check("admin socket", path); err != nil {
		return nil, err
	}
	if err := privateSocket(path); err != nil {
		return nil, err
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
	if err != nil {
		return nil, err
	}
	c := conn.(*net.UnixConn)
	peer, err := credentials(c)
	if err != nil {
		_ = c.Close()
		return nil, err
	}
	if peer.UID != uint32(os.Geteuid()) {
		_ = c.Close()
		return nil, fmt.Errorf("admin server uid mismatch")
	}
	if expectedPID != 0 && (peer.PID == nil || int(*peer.PID) != expectedPID) {
		_ = c.Close()
		return nil, fmt.Errorf("admin server process mismatch or unsupported PID credentials")
	}
	return c, nil
}

// exchangeDeadline bounds one exchange by ioTimeout or the context's
// earlier deadline.
func exchangeDeadline(ctx context.Context, c *net.UnixConn) error {
	return exchangeWithin(ctx, c, ioTimeout)
}

func exchangeWithin(ctx context.Context, c *net.UnixConn, limit time.Duration) error {
	deadline := time.Now().Add(limit)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	return c.SetDeadline(deadline)
}

// readFrameLimit reads one newline-terminated UTF-8 frame of at most limit
// bytes, growing its buffer only as data arrives.
func readFrameLimit(r io.Reader, limit int) ([]byte, error) {
	raw, err := bufio.NewReader(io.LimitReader(r, int64(limit)+1)).ReadBytes('\n')
	if err != nil || len(raw) > limit {
		return nil, fmt.Errorf("admin frame must be one newline-terminated JSON object, at most %d bytes", limit)
	}
	if !utf8.Valid(raw) {
		return nil, fmt.Errorf("invalid admin UTF-8")
	}
	return raw, nil
}

// writeFrameLimit is writeFrame with a caller's bound.
func writeFrameLimit(w io.Writer, value any, limit int) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if len(raw)+1 > limit {
		return fmt.Errorf("admin response exceeds bound")
	}
	n, err := w.Write(append(raw, '\n'))
	if err == nil && n != len(raw)+1 {
		return io.ErrShortWrite
	}
	return err
}
