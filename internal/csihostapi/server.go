package csihostapi

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"sync"
	"syscall"
	"time"

	"git.buetow.org/homelabfs/internal/csirecord"
	"git.buetow.org/homelabfs/internal/secevent"
)

// ListenAndServe serves on exactly the configured address until ctx ends, then
// returns nil. It closes the connections at once and returns when the last
// running Backend call has; such a call's reply is lost, and the caller repeats
// the request.
func (s *Server) ListenAndServe(ctx context.Context) error {
	network := "tcp6"
	if s.c.Listen.Addr().Is4() {
		network = "tcp4"
	}
	var lc net.ListenConfig
	l, err := lc.Listen(ctx, network, s.c.Listen.String())
	if err != nil {
		return err
	}
	return s.serve(ctx, l)
}

func (s *Server) serve(ctx context.Context, l net.Listener) error {
	var running sync.WaitGroup
	defer running.Wait()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(ctx, func() { _ = l.Close() })()
	defer func() { _ = l.Close() }()
	handshakes, connections := make(chan struct{}, maxHandshakes), make(chan struct{}, maxConnections)
	for {
		conn, err := l.Accept()
		switch {
		case ctx.Err() != nil:
			if err == nil {
				_ = conn.Close()
			}
			return nil
		case errors.Is(err, syscall.EMFILE) || errors.Is(err, syscall.ENFILE):
			// The process is out of descriptors; that can pass.
			select {
			case <-ctx.Done():
			case <-time.After(100 * time.Millisecond):
			}
			continue
		case err != nil:
			return err
		}
		if !s.admits(conn.RemoteAddr()) || !take(handshakes) {
			s.event(secevent.HostAPIConnectionRefused, "", csirecord.ID{})
			_ = conn.Close()
			continue
		}
		running.Go(func() { s.connection(ctx, conn, handshakes, connections) })
	}
}

func take(slots chan struct{}) bool {
	select {
	case slots <- struct{}{}:
		return true
	default:
		return false
	}
}

// admits is the rule of the exports too: the guest's address and a source port
// that only a privileged process there can bind. It is a filter, not an
// identity; the certificate is that.
func (s *Server) admits(a net.Addr) bool {
	from, err := netip.ParseAddrPort(a.String())
	return err == nil && from.Addr().Unmap() == s.c.Client && (from.Port() < 1024 || s.anyPort)
}

func (s *Server) connection(ctx context.Context, raw net.Conn, handshakes, connections chan struct{}) {
	defer context.AfterFunc(ctx, func() { _ = raw.Close() })()
	conn := tls.Server(raw, s.tls)
	defer func() { _ = conn.Close() }()
	err := raw.SetDeadline(time.Now().Add(s.limits.handshake))
	if err == nil {
		err = conn.HandshakeContext(ctx)
	}
	<-handshakes
	switch {
	case ctx.Err() != nil:
		return
	case errors.Is(err, errWorker):
		s.event(secevent.HostAPIWorkerRefused, "", csirecord.ID{})
		return
	case err != nil:
		s.event(secevent.HostAPIHandshakeFailed, "", csirecord.ID{})
		return
	case !take(connections):
		s.event(secevent.HostAPIConnectionRefused, "", csirecord.ID{})
		return
	}
	defer func() { <-connections }()
	for s.exchange(ctx, conn) {
	}
}

// exchange serves one request. It returns false when the connection is done.
func (s *Server) exchange(ctx context.Context, conn *tls.Conn) bool {
	var head [4]byte
	if conn.SetReadDeadline(time.Now().Add(s.limits.idle)) != nil {
		return false
	}
	if _, err := io.ReadFull(conn, head[:1]); err != nil {
		return false
	}
	deadline := time.Now().Add(s.limits.request)
	if conn.SetReadDeadline(deadline) != nil {
		return false
	}
	// late refuses a request that did not arrive in time. A connection that
	// broke in the middle of one is just gone.
	late := func(err error) bool {
		if errors.Is(err, os.ErrDeadlineExceeded) {
			s.reply(conn, nil, s.refuse(secevent.HostAPIRequestExpired, "", csirecord.ID{}, CodeDeadline, "request-expired"))
		}
		return false
	}
	if _, err := io.ReadFull(conn, head[1:]); err != nil {
		return late(err)
	}
	size := binary.BigEndian.Uint32(head[:])
	if size == 0 || size > MaxRequest {
		s.reply(conn, nil, s.refuse(secevent.HostAPIRequestMalformed, "", csirecord.ID{}, CodeInvalid, "request-size"))
		return false
	}
	body := make([]byte, size)
	if _, err := io.ReadFull(conn, body); err != nil {
		return late(err)
	}
	if !s.valid(conn.ConnectionState()) {
		s.reply(conn, nil, s.refuse(secevent.HostAPICredentialExpired, "", csirecord.ID{}, CodeDenied, "certificate-expired"))
		return false
	}
	// Stopping the server closes the connection but not a running step.
	work, cancel := context.WithDeadline(context.WithoutCancel(ctx), deadline)
	defer cancel()
	result, refusal := s.answer(work, body)
	return s.reply(conn, result, refusal)
}

func (s *Server) reply(conn *tls.Conn, result any, refusal *Error) bool {
	frame, err := encodeResponse(result, refusal)
	if err != nil {
		s.log("", err)
		if frame, err = encodeResponse(nil, &Error{CodeInternal, "internal"}); err != nil {
			return false
		}
	}
	if conn.SetWriteDeadline(time.Now().Add(s.limits.reply)) != nil {
		return false
	}
	if _, err = conn.Write(frame); err != nil {
		// A TLS close would wait again for a caller that does not read.
		_ = conn.NetConn().Close()
		return false
	}
	return true
}

func encodeResponse(result any, refusal *Error) ([]byte, error) {
	raw := json.RawMessage("null")
	if refusal == nil {
		var err error
		if raw, err = json.Marshal(result); err != nil {
			return nil, err
		}
	}
	body, err := json.Marshal(Response{Version: Version, Result: raw, Error: refusal})
	if err != nil {
		return nil, err
	}
	if len(body) > MaxResponse {
		return nil, errors.New("response exceeds its bound")
	}
	return append(binary.BigEndian.AppendUint32(nil, uint32(len(body))), body...), nil
}

// refuse records a refusal by the server itself.
func (s *Server) refuse(r secevent.Reason, o Operation, volume csirecord.ID, code Code, reason string) *Error {
	s.event(r, o, volume)
	return &Error{code, reason}
}

func (s *Server) log(o Operation, err error) {
	if s.c.Log != nil {
		s.c.Log.Error("CSI host API call failed", "operation", string(o), "error", err)
	}
}
