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
	r.note(verify(errors.New(secret)))
	if err := r.with(ErrUnavailable); !errors.Is(err, ErrUnavailable) || !errors.As(err, new(RefusedTLS)) {
		t.Errorf("with a refusal: %v", err)
	}
	if err := r.with(ErrDenied); errors.As(err, new(RefusedTLS)) {
		t.Errorf("a member that denies was reached: %v", err)
	}
}
