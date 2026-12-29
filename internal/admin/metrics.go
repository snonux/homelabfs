package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// metricsOperation is the opt-in metrics exposition (task p15;
// docs/spec/Observability.md, "Exposition and listener"). Without a
// Config.Metrics hook, the default, it is an unrecognized operation exactly
// as before: denied and audited like every other unknown name.
const metricsOperation = "metrics"

// MaxMetricsReply bounds the metrics reply object, without its newline. It
// is the one exception to the admin1.0 16 KiB frame bound, for this reply only.
const MaxMetricsReply = 1 << 20

// metricsResponse answers an authorized metrics read. The hook returns the
// complete reply object on one line (metrics.EncodeAdminReply), which is sent
// as it is. Control fields, a failing hook and a reply that is empty, larger
// than the bound or not one line answer an error, never part of a reply.
func (s *Server) metricsResponse(ctx context.Context, r Request) Response {
	response := Response{Version: protocolVersion}
	if r.Fault != "" || r.Enabled || r.ExpectedNode != "" || r.ExpectedVolume != "" || r.ExpectedGeneration != "" {
		response.Error = "metrics has no control fields"
		return response
	}
	raw, err := s.config.Metrics(ctx)
	switch {
	case err != nil || len(raw) == 0 || bytes.IndexByte(raw, '\n') >= 0:
		response.Error = "metrics unavailable"
	case len(raw) > MaxMetricsReply:
		response.Error = "metrics exceed admin bound"
	default:
		response.metrics = raw
	}
	return response
}

// writeResponse writes the metrics reply of a served metrics read, and every
// other response as one admin1.0 frame.
func writeResponse(w io.Writer, r Response) error {
	if r.metrics == nil {
		return writeFrame(w, r)
	}
	n, err := w.Write(append(bytes.Clone(r.metrics), '\n'))
	if err == nil && n != len(r.metrics)+1 {
		return io.ErrShortWrite
	}
	return err
}

// CallMetrics asks the private socket at path for its metrics reply object
// and returns it undecoded (metrics.DecodeAdminReply).
func CallMetrics(ctx context.Context, path string) ([]byte, error) {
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
	if err := writeFrame(c, Request{Version: protocolVersion, Operation: metricsOperation}); err != nil {
		return nil, err
	}
	raw, err := readFrameLimit(c, MaxMetricsReply+1)
	if err != nil {
		return nil, err
	}
	var failed struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(raw, &failed); err != nil {
		return nil, fmt.Errorf("metrics reply: %w", err)
	}
	if failed.Error != "" {
		return nil, errors.New(failed.Error)
	}
	return raw[:len(raw)-1], nil
}
