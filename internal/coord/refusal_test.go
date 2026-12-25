package coord

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
)

// Each cause has its own text, and none quotes what the certificate or the
// network said.
func TestRefusedTLS(t *testing.T) {
	const secret = "secret.example"
	leaf := &x509.Certificate{DNSNames: []string{secret}}
	verify := func(err error) error {
		return fmt.Errorf("handshake: %w", &tls.CertificateVerificationError{UnverifiedCertificates: []*x509.Certificate{leaf}, Err: err})
	}
	for want, err := range map[string]error{
		"etcd refuses this node's certificate: tls: bad": &net.OpError{Op: "remote error", Err: errors.New("tls: bad certificate")},
		"etcd refuses the TLS handshake: tls: internal":  &net.OpError{Op: "remote error", Err: errors.New("tls: internal error")},
		"unknown authority":          verify(x509.UnknownAuthorityError{Cert: leaf}),
		"another name":               verify(x509.HostnameError{Certificate: leaf, Host: secret}),
		"expired or not yet":         verify(x509.CertificateInvalidError{Cert: leaf, Reason: x509.Expired, Detail: secret}),
		"refuses etcd's certificate": verify(errors.New(secret)),
	} {
		if got := string(refusedTLS(err)); !strings.Contains(got, want) || strings.Contains(got, secret) {
			t.Errorf("%q for %v, want %q", got, err, want)
		}
	}
	for _, err := range []error{errors.New(secret), &net.OpError{Op: "dial", Err: errors.New("connection refused")}} {
		if got := refusedTLS(err); got != "" {
			t.Errorf("%v is no refusal: %q", err, got)
		}
	}
	var r refusals
	if err := r.with(ErrUnavailable); !errors.Is(err, ErrUnavailable) || errors.As(err, new(RefusedTLS)) {
		t.Errorf("without a refusal: %v", err)
	}
	r.note("a", verify(errors.New(secret)))
	if err := r.with(ErrUnavailable); !errors.Is(err, ErrUnavailable) || !errors.As(err, new(RefusedTLS)) {
		t.Errorf("with a refusal: %v", err)
	}
	if err := r.with(ErrDenied); errors.As(err, new(RefusedTLS)) {
		t.Errorf("a member that denies was reached: %v", err)
	}
}

// A read is refused for the certificate only if every endpoint refused. What some did is
// told beside an error that can pass.
func TestRefusedByEveryEndpoint(t *testing.T) {
	refusal := &net.OpError{Op: "remote error", Err: errors.New("tls: bad certificate")}
	r := refusals{endpoints: 2}
	named := func() bool {
		err := r.everywhere(fmt.Errorf("%w: away", ErrUnavailable))
		if !errors.Is(err, ErrUnavailable) {
			t.Fatalf("no wait any more: %v", err)
		}
		return errors.As(err, new(RefusedTLS))
	}
	if named() {
		t.Fatal("nobody refused")
	}
	r.note("a:1", refusal)
	r.note("a:1", refusal)
	if err := r.everywhere(ErrUnavailable); named() || !strings.Contains(err.Error(), "1 of 2 endpoints refused: etcd refuses this node's certificate") {
		t.Fatalf("one of two: %v", err)
	}
	r.note("b:1", errors.New("connection reset"))
	if named() {
		t.Fatal("the second one is only away")
	}
	r.note("b:1", refusal)
	if !named() {
		t.Fatal("both refused")
	}
	if err := r.everywhere(ErrDenied); errors.As(err, new(RefusedTLS)) {
		t.Fatalf("a member that denies was reached: %v", err)
	}
	r.accepted("b:1")
	if named() {
		t.Fatal("the second one let this node in")
	}
}

// A connection over which something came takes its endpoint out again, and one that ends
// with a refusal puts it in: TLS 1.3 refuses a client only after its handshake.
func TestConnectionTellsItsEndpoint(t *testing.T) {
	r := &refusals{endpoints: 1}
	refusal := &net.OpError{Op: "remote error", Err: errors.New("tls: bad certificate")}
	r.note("a:1", refusal)
	here, there := net.Pipe()
	c := &notingConn{Conn: here, refusals: r, endpoint: "a:1"}
	go func() {
		_, _ = there.Write([]byte("x"))
		_ = there.Close()
	}()
	if _, err := c.Read(make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	if err := r.everywhere(ErrUnavailable); errors.As(err, new(RefusedTLS)) {
		t.Fatalf("it let this node in: %v", err)
	}
	if _, err := c.Read(make([]byte, 1)); err == nil {
		t.Fatal("the end is not told")
	}
	c = &notingConn{Conn: refusingConn{here, refusal}, refusals: r, endpoint: "a:1"}
	_, _ = c.Read(nil)
	if err := r.everywhere(ErrUnavailable); !errors.As(err, new(RefusedTLS)) {
		t.Fatalf("it refuses: %v", err)
	}
}

type refusingConn struct {
	net.Conn
	err error
}

func (c refusingConn) Read([]byte) (int, error) { return 0, c.err }
