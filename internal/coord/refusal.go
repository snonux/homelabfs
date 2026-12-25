package coord

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"maps"
	"net"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc/credentials"
)

// RefusedTLS is why no connection to etcd came about although a member was
// reached: one side refused the other's certificate or the handshake. The client
// library tells it to its logger only, and a Quiet client has none. The text is
// one of a few fixed ones; it never holds anything of a certificate, a name, an
// address or a path. A read that fails with ErrUnavailable wraps it.
type RefusedTLS string

func (r RefusedTLS) Error() string { return string(r) }

// refusals keeps the last RefusedTLS of a client's connections. A read that is
// answered clears it.
//
// It also keeps, by endpoint, those whose last connection ended so. An endpoint
// that let this node in is taken out again; one that is only away stays as it is.
type refusals struct {
	last atomic.Pointer[RefusedTLS]

	endpoints int // of a Quiet client; else 0, and by stays empty
	mu        sync.Mutex
	by        map[string]RefusedTLS
}

func (r *refusals) note(endpoint string, err error) {
	cause := refusedTLS(err)
	if cause == "" {
		return
	}
	r.last.Store(&cause)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.by == nil {
		r.by = map[string]RefusedTLS{}
	}
	r.by[endpoint] = cause
}

// accepted notes that an endpoint sent something over a connection, which it
// does only after it took this node's certificate.
func (r *refusals) accepted(endpoint string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.by, endpoint)
}

// with adds the refusal, if there is one, to the error of a read.
func (r *refusals) with(err error) error {
	if cause := r.last.Load(); cause != nil && errors.Is(err, ErrUnavailable) {
		return fmt.Errorf("%w: %w", err, *cause)
	}
	return err
}

// everywhere wraps the refusal only if every endpoint refused: then no wait helps.
// If some did, the others may only be away for a moment, so that is told as text and
// the error stays one that can pass by itself.
func (r *refusals) everywhere(err error) error {
	if !errors.Is(err, ErrUnavailable) {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.by) == 0 {
		return err
	}
	cause := r.by[slices.Min(slices.Collect(maps.Keys(r.by)))] // of several always the same one
	if len(r.by) < r.endpoints {
		return fmt.Errorf("%w (%d of %d endpoints refused: %s)", err, len(r.by), r.endpoints, string(cause))
	}
	return fmt.Errorf("%w: every endpoint refused: %w", err, cause)
}

func refusedTLS(err error) RefusedTLS {
	// The other side's alert. Its text comes from a table in crypto/tls. TLS 1.3
	// sends the refusal of a client's certificate only after the client's handshake
	// has ended, so it comes with the first read.
	if alert := (*net.OpError)(nil); errors.As(err, &alert) && alert.Op == "remote error" {
		if text := alert.Err.Error(); strings.Contains(text, "certificate") {
			return RefusedTLS("etcd refuses this node's certificate: " + text)
		}
		return RefusedTLS("etcd refuses the TLS handshake: " + alert.Err.Error())
	}
	var (
		refused *tls.CertificateVerificationError
		unknown x509.UnknownAuthorityError
		name    x509.HostnameError
		invalid x509.CertificateInvalidError
	)
	switch {
	case !errors.As(err, &refused):
		return ""
	case errors.As(err, &unknown):
		return "this node refuses etcd's certificate: signed by an unknown authority"
	case errors.As(err, &name):
		return "this node refuses etcd's certificate: made out to another name"
	case errors.As(err, &invalid) && invalid.Reason == x509.Expired:
		return "this node refuses etcd's certificate: expired or not yet valid"
	}
	return "this node refuses etcd's certificate"
}

// notingCredentials are TLS credentials that change nothing and note refusals. The
// authority of a handshake is the host and port of its endpoint.
type notingCredentials struct {
	credentials.TransportCredentials
	refusals *refusals
}

func (c notingCredentials) ClientHandshake(ctx context.Context, authority string, raw net.Conn) (net.Conn, credentials.AuthInfo, error) {
	conn, info, err := c.TransportCredentials.ClientHandshake(ctx, authority, raw)
	if err != nil {
		c.refusals.note(authority, err)
		return conn, info, err
	}
	return &notingConn{Conn: conn, refusals: c.refusals, endpoint: authority}, info, nil
}

func (c notingCredentials) Clone() credentials.TransportCredentials {
	return notingCredentials{c.TransportCredentials.Clone(), c.refusals}
}

type notingConn struct {
	net.Conn
	refusals *refusals
	endpoint string
	accepted atomic.Bool
	failed   atomic.Bool // a write
}

// lastRead bounds the read before a Close. After a failed write the connection is
// over, so what there is to read is there already.
const lastRead = 100 * time.Millisecond

func (c *notingConn) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	if err != nil {
		c.failed.Store(true)
	}
	return n, err
}

// Close reads first if a write failed and nothing was ever read. A member that
// refuses closes at once, so the library's next write can fail before it reads; it
// then closes, and the alert that says why would be thrown away unread.
func (c *notingConn) Close() error {
	if c.failed.Load() && !c.accepted.Load() && c.SetReadDeadline(time.Now().Add(lastRead)) == nil {
		_, _ = c.Read(make([]byte, 1)) // it notes what it reads
	}
	return c.Conn.Close()
}

func (c *notingConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if n > 0 && !c.accepted.Swap(true) {
		c.refusals.accepted(c.endpoint)
	}
	if err != nil {
		c.refusals.note(c.endpoint, err)
	}
	return n, err
}
