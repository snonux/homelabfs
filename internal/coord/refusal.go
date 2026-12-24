package coord

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync/atomic"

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
type refusals struct{ last atomic.Pointer[RefusedTLS] }

func (r *refusals) note(err error) {
	if cause := refusedTLS(err); cause != "" {
		r.last.Store(&cause)
	}
}

// with adds the refusal, if there is one, to the error of a read.
func (r *refusals) with(err error) error {
	if cause := r.last.Load(); cause != nil && errors.Is(err, ErrUnavailable) {
		return fmt.Errorf("%w: %w", err, *cause)
	}
	return err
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

// notingCredentials are TLS credentials that change nothing and note refusals.
type notingCredentials struct {
	credentials.TransportCredentials
	refusals *refusals
}

func (c notingCredentials) ClientHandshake(ctx context.Context, authority string, raw net.Conn) (net.Conn, credentials.AuthInfo, error) {
	conn, info, err := c.TransportCredentials.ClientHandshake(ctx, authority, raw)
	if err != nil {
		c.refusals.note(err)
		return conn, info, err
	}
	return notingConn{conn, c.refusals}, info, nil
}

func (c notingCredentials) Clone() credentials.TransportCredentials {
	return notingCredentials{c.TransportCredentials.Clone(), c.refusals}
}

type notingConn struct {
	net.Conn
	refusals *refusals
}

func (c notingConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if err != nil {
		c.refusals.note(err)
	}
	return n, err
}
