package csihostapi

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/netip"
	"os"
	"syscall"
	"time"

	"git.buetow.org/homelabfs/internal/csirecord"
)

// ClientConfig configures a Client; every field is required.
type ClientConfig struct {
	Cluster csirecord.ID
	Worker  string
	// Host is the colocated host's API, the only one this node service asks.
	Host netip.AddrPort
	// Certificate is the node service's own, for Identity(Cluster, Worker).
	// ServerCA issues the host's; the system's CAs are never used.
	Certificate tls.Certificate
	ServerCA    *x509.Certificate
}

const (
	// maxCalls stays below maxHandshakes, so that the server never refuses the
	// node service for its own number of connections.
	maxCalls = maxHandshakes - 1
	// callTimeout is longer than the server's own bounds together.
	callTimeout = 45 * time.Second
	// The kernel's NFS client takes its reserved source ports from 665 to 1023.
	firstSourcePort, lastSourcePort = 512, 664
)

// Client is the node service's side of the API. It keeps the connection rules
// of docs/spec/CSI-host-api.md: every request has its own connection from a
// reserved source port, which is reset before the call returns, so nothing of
// it is left when the caller repeats the request.
//
// Every error of a call is or wraps an *Error. A connection that failed is
// unavailable "host-unreachable" or deadline "host-deadline"; the outcome of
// the request is then unknown.
type Client struct {
	c       ClientConfig
	tls     *tls.Config
	calls   chan struct{}
	anyPort bool // tests only: do not bind a reserved source port
}

// NewClient checks the configuration. It opens nothing.
func NewClient(c ClientConfig) (*Client, error) {
	bad := func(format string, args ...any) (*Client, error) {
		return nil, fmt.Errorf("csihostapi client: "+format, args...)
	}
	if !c.Cluster.Valid() || !label.MatchString(c.Worker) || !hostOnly(c.Host.Addr()) || c.Host.Port() == 0 {
		return bad("cluster, worker or host address")
	}
	if len(c.Certificate.Certificate) == 0 || c.Certificate.PrivateKey == nil || c.ServerCA == nil || !c.ServerCA.IsCA {
		return bad("certificate or server CA is missing")
	}
	leaf, err := x509.ParseCertificate(c.Certificate.Certificate[0])
	if err != nil {
		return bad("certificate: %w", err)
	}
	if len(leaf.URIs) != 1 || leaf.URIs[0].String() != Identity(c.Cluster, c.Worker) {
		return bad("the certificate is not worker %s's", c.Worker)
	}
	roots := x509.NewCertPool()
	roots.AddCert(c.ServerCA)
	return &Client{c: c, calls: make(chan struct{}, maxCalls), anyPort: testAnyPort && os.Geteuid() != 0, tls: &tls.Config{
		MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{c.Certificate}, RootCAs: roots, ServerName: c.Host.Addr().String(),
	}}, nil
}

// Status asks for the host's report on one view.
func (c *Client) Status(ctx context.Context, volume csirecord.ID, view string) (StatusResult, error) {
	return call(ctx, c, OpStatus, ViewRequest{volume, view}, func(r StatusResult) error {
		if r.Stage != nil && (r.Stage.Volume != volume || r.Stage.View != view) {
			return errors.New("another view's stage")
		}
		return r.check()
	})
}

// Stage asks for a stage and its claim.
func (c *Client) Stage(ctx context.Context, r csirecord.StageRequest) (StageResult, error) {
	return call(ctx, c, OpStage, r, func(r StageResult) error {
		if r.Stage == 0 || r.RootFileID == 0 || r.Export.Addr() != c.c.Host.Addr() || r.Export.Port() == 0 {
			return errors.New("an incomplete or foreign export")
		}
		return nil
	})
}

// Unstage ends a stage of which the guest has nothing mounted any more.
func (c *Client) Unstage(ctx context.Context, r UnstageRequest) error {
	_, err := call(ctx, c, OpUnstage, r, func(Empty) error { return nil })
	return err
}

// Publish records a publication and returns its generation.
func (c *Client) Publish(ctx context.Context, r csirecord.PublishRequest) (uint64, error) {
	p, err := call(ctx, c, OpPublish, r, func(p PublishResult) error {
		if p.Publication == 0 {
			return errors.New("no publication generation")
		}
		return nil
	})
	return p.Publication, err
}

// Unpublish ends a publication whose bind mount is gone.
func (c *Client) Unpublish(ctx context.Context, r UnpublishRequest) error {
	_, err := call(ctx, c, OpUnpublish, r, func(Empty) error { return nil })
	return err
}

func call[T any](ctx context.Context, c *Client, o Operation, request any, check func(T) error) (T, error) {
	var none T
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	select {
	case c.calls <- struct{}{}:
		defer func() { <-c.calls }()
	case <-ctx.Done():
		return none, broken(ctx, o, ctx.Err())
	}
	raw, err := json.Marshal(request)
	if err != nil {
		return none, broken(ctx, o, err)
	}
	body, err := json.Marshal(Request{Version: Version, Operation: o, Request: raw})
	if err != nil {
		return none, broken(ctx, o, err)
	}
	reply, err := c.exchange(ctx, body)
	if err != nil {
		return none, broken(ctx, o, err)
	}
	r, err := decode[Response](reply)
	switch {
	case err != nil || r.Version != Version:
		return none, malformed(o, err)
	case r.Error != nil:
		if r.Error.Code == "" || !label.MatchString(r.Error.Reason) {
			return none, malformed(o, errors.New("refusal without a code or reason"))
		}
		return none, r.Error
	}
	v, err := decode[T](r.Result)
	if err == nil {
		err = check(v)
	}
	if err != nil {
		return none, malformed(o, err)
	}
	return v, nil
}

// exchange sends one request on its own connection and resets that before it
// returns, so that a request which has not left the guest yet never does.
func (c *Client) exchange(ctx context.Context, body []byte) ([]byte, error) {
	raw, err := c.dial(ctx)
	if err != nil {
		return nil, err
	}
	reset := func() {
		if t, ok := raw.(*net.TCPConn); ok {
			_ = t.SetLinger(0)
		}
		_ = raw.Close()
	}
	defer reset()
	defer context.AfterFunc(ctx, reset)()
	conn := tls.Client(raw, c.tls)
	if err := conn.HandshakeContext(ctx); err != nil {
		return nil, err
	}
	if _, err := conn.Write(append(binary.BigEndian.AppendUint32(nil, uint32(len(body))), body...)); err != nil {
		return nil, err
	}
	var head [4]byte
	if _, err := io.ReadFull(conn, head[:]); err != nil {
		return nil, err
	}
	size := binary.BigEndian.Uint32(head[:])
	if size == 0 || size > MaxResponse {
		return nil, fmt.Errorf("response of %d bytes", size)
	}
	reply := make([]byte, size)
	_, err = io.ReadFull(conn, reply)
	return reply, err
}

// dial connects from a free reserved source port, which needs root.
func (c *Client) dial(ctx context.Context) (net.Conn, error) {
	const ports = lastSourcePort - firstSourcePort + 1
	start := rand.IntN(ports)
	for i := range ports {
		var d net.Dialer
		if !c.anyPort {
			d.LocalAddr = &net.TCPAddr{Port: firstSourcePort + (start+i)%ports}
		}
		conn, err := d.DialContext(ctx, "tcp", c.c.Host.String())
		if errors.Is(err, syscall.EADDRINUSE) || errors.Is(err, syscall.EADDRNOTAVAIL) {
			continue
		}
		return conn, err
	}
	return nil, errors.New("no reserved source port is free")
}

// Answered reports whether a call's error, nil included, is the host's own
// answer, readable or not. Without one the request may still be carried out, now
// or later: the server does not stop because the caller has gone.
func Answered(err error) bool {
	if err == nil {
		return true
	}
	var e *Error
	return errors.As(err, &e) && e.Reason != reasonUnreachable && e.Reason != reasonDeadline
}

// OutcomeKnown reports whether a call's error, nil included, also settles what
// the call did: nothing of it can take effect later. Every answer does so, except
// that of a host whose record store failed: its last write may be there after a
// restart of the daemon.
func OutcomeKnown(err error) bool {
	var e *Error
	return Answered(err) && (!errors.As(err, &e) || e.Reason != reasonRecordsFailed)
}

// ReasonViewNotAllowed is the refusal of a view outside the allowlist.
const ReasonViewNotAllowed = "view-not-allowed"

const (
	reasonUnreachable = "host-unreachable"
	reasonDeadline    = "host-deadline"

	reasonRecordsFailed = "records-failed"
)

// broken is a call whose outcome is unknown.
func broken(ctx context.Context, o Operation, err error) error {
	e := &Error{CodeUnavailable, reasonUnreachable}
	if ctx.Err() != nil {
		e = &Error{CodeDeadline, reasonDeadline}
	}
	return fmt.Errorf("%w: %s: %v", e, o, err)
}

func malformed(o Operation, err error) error {
	return fmt.Errorf("%w: %s: %v", &Error{CodeInternal, "malformed-response"}, o, err)
}
