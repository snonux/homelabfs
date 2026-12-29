package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
)

// Serving the emergency operations (EW1; docs/spec/Administration.md,
// "Emergency administration codecs (EM24)" and "EW1 daemon dispatch").
// Off by default: only a server whose Config.Emergency is set routes the
// names that service knows to it, and only then (or with Config.Loss) reads
// frames above the admin1.0 bound. The service owns decoding (the strict
// emergencyadmin codecs, which import this package), authorization and the
// audit; the server adds the kernel-observed peer and serializes the
// Recovery-level operations like controls. Every other name keeps the
// admin1.0 path, its 16 KiB frame bound included.

// EmergencyService answers the emergency operations. Level reports an
// operation's privilege level and whether the service serves it; Serve
// answers one raw request frame. A non-nil error is the response error;
// the reply is returned with it.
type EmergencyService interface {
	Level(op string) (Level, bool)
	Serve(ctx context.Context, peer Peer, raw []byte) (json.RawMessage, error)
}

// serveEmergency answers raw when the service names its operation; ok is
// false otherwise. The service gets the frame without its newline.
func (s *Server) serveEmergency(ctx context.Context, peer Peer, raw []byte) (Response, bool) {
	var head struct {
		Operation string `json:"operation"`
	}
	if s.config.Emergency == nil || json.Unmarshal(raw, &head) != nil {
		return Response{}, false
	}
	level, known := s.config.Emergency.Level(head.Operation)
	if !known {
		return Response{}, false
	}
	if level != Read {
		s.control.Lock()
		defer s.control.Unlock()
	}
	reply, err := s.config.Emergency.Serve(ctx, peer, bytes.TrimSuffix(raw, []byte("\n")))
	response := Response{Version: protocolVersion, Emergency: reply}
	if err != nil {
		response.Error = err.Error()
	}
	return response, true
}

// CallEmergency sends one raw emergency request frame (canonical
// emergencyadmin request bytes) to the private socket after the same
// server checks as Call. The reply is returned with a response error.
func CallEmergency(ctx context.Context, path string, frame []byte) (json.RawMessage, error) {
	if len(frame) > maxLossFrame {
		return nil, fmt.Errorf("emergency request exceeds %d bytes", maxLossFrame)
	}
	c, err := dialPrivate(ctx, path, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = c.Close() }()
	if err := exchangeDeadline(ctx, c, ioTimeout); err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	if _, err := c.Write(append(append([]byte(nil), frame...), '\n')); err != nil {
		return nil, err
	}
	raw, err := readFrameLimit(c, maxLossFrame)
	if err != nil {
		return nil, err
	}
	var response Response
	if err := json.Unmarshal(raw, &response); err != nil {
		return nil, err
	}
	if response.Version != protocolVersion {
		return nil, fmt.Errorf("unsupported admin response")
	}
	if response.Error != "" {
		return response.Emergency, errors.New(response.Error)
	}
	return response.Emergency, nil
}
