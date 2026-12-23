package csihostapi

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/csirecord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/secevent"
)

// View is one entry of the canary allowlist.
type View struct {
	Volume csirecord.ID
	Name   string
	// ReadOnly and Subtree describe the view in the canary mapping. A read-only one is
	// staged and published only as MULTI_NODE_READER_ONLY, and no other one is. Until the
	// daemon serves subtrees (D8), Stage and Publish of one are refused.
	ReadOnly, Subtree bool
}

// Config configures a Server. Everything but SecurityEvents and Log is
// required.
type Config struct {
	Cluster csirecord.ID
	// Worker is the colocated worker, the only one that is served. It must be
	// the worker of the Backend's record store; nothing checks that.
	Worker string
	// Listen is the host's own address on the host-only network, with the
	// API's own port (D2). Client is the guest's address there; its source
	// port must be below 1024.
	Listen netip.AddrPort
	Client netip.Addr
	// Certificate is the server's, for the Listen address. ClientCA issues
	// node service certificates and should issue nothing else; the system's
	// CAs are never used.
	Certificate tls.Certificate
	ClientCA    *x509.Certificate
	Views       []View
	Backend     Backend
	// SecurityEvents gets one event per refusal by the server itself. A
	// Backend's refusal, for example a claim held elsewhere, is a normal answer
	// that kubelet retries, and is not an event.
	SecurityEvents secevent.Hook
	// Log gets the text of a Backend's internal errors, which the caller never
	// sees.
	Log *slog.Logger
}

// The bounds are fixed. Handshakes have their own, so that callers without a
// certificate cannot use up the connections of one that has it.
const (
	maxHandshakes  = 4
	maxConnections = 8
	// MaxRequest holds the longest valid request: a 4096-byte target path in
	// which JSON spells every byte with six.
	MaxRequest = 32 << 10
	// MaxResponse holds every stage record that a record file can.
	MaxResponse = 1<<20 + 4<<10
)

// limits are the time bounds; only tests change them.
type limits struct {
	handshake time.Duration // from accept to a verified certificate
	idle      time.Duration // between two requests
	request   time.Duration // from a request's first byte to the end of its work
	reply     time.Duration // to write one response
}

var defaultLimits = limits{handshake: 5 * time.Second, idle: 2 * time.Minute, request: 30 * time.Second, reply: 5 * time.Second}

// testLoopback admits loopback addresses and testAnyPort unreserved source
// ports; only tests set them.
var testLoopback, testAnyPort bool

// AdmitLoopbackForTest lets another package's tests run a Server on loopback
// with an unprivileged client. A Client of such a test that is not root takes any
// source port, so that the test runs for every user; root's still takes a reserved
// one. It panics outside a test binary.
func AdmitLoopbackForTest(on bool) {
	if !testing.Testing() {
		panic("csihostapi: AdmitLoopbackForTest outside a test")
	}
	testLoopback, testAnyPort = on, on
}

type viewKey struct {
	volume csirecord.ID
	name   string
}

// Server serves the API of one host to its one colocated worker.
type Server struct {
	c        Config
	identity string
	views    map[viewKey]View
	tls      *tls.Config
	limits   limits
	now      func() time.Time
	anyPort  bool // tests only: admit source ports that are not reserved
}

// Identity is the name of a worker's node service certificate: its one URI,
// bound to the cluster and to this role, so that no other certificate of the
// same CA is one by accident. The certificate has no other URI and no DNS, IP
// or email name. The common name and other name types are not looked at.
func Identity(cluster csirecord.ID, worker string) string {
	return "homelabfs-csi://" + cluster.String() + "/node/" + worker
}

// New checks the whole configuration. It opens nothing.
func New(c Config) (*Server, error) {
	bad := func(format string, args ...any) (*Server, error) {
		return nil, fmt.Errorf("csihostapi: "+format, args...)
	}
	if !c.Cluster.Valid() || !label.MatchString(c.Worker) || c.Backend == nil {
		return bad("cluster, worker and backend are required")
	}
	if !hostOnly(c.Listen.Addr()) || c.Listen.Port() < 1024 || c.Listen.Port() == 2049 {
		return bad("listen address %s is not a private address with an unreserved port", c.Listen)
	}
	if !hostOnly(c.Client) || c.Client.Is4() != c.Listen.Addr().Is4() || c.Client == c.Listen.Addr() && !testLoopback {
		return bad("client address %s is not another private address of the listen address's family", c.Client)
	}
	s := &Server{c: c, identity: Identity(c.Cluster, c.Worker), views: map[viewKey]View{}, limits: defaultLimits, now: time.Now, anyPort: testAnyPort}
	for _, v := range c.Views {
		k := viewKey{v.Volume, v.Name}
		if _, twice := s.views[k]; twice || !v.Volume.Valid() || !label.MatchString(v.Name) {
			return bad("view %s/%q is invalid or listed twice", v.Volume, v.Name)
		}
		s.views[k] = v
	}
	if len(s.views) == 0 {
		return bad("the view allowlist is empty")
	}
	if len(c.Certificate.Certificate) == 0 || c.Certificate.PrivateKey == nil {
		return bad("no server certificate")
	}
	leaf, err := x509.ParseCertificate(c.Certificate.Certificate[0])
	if err != nil {
		return bad("server certificate: %w", err)
	}
	if err := leaf.VerifyHostname(c.Listen.Addr().String()); err != nil || !slices.Contains(leaf.ExtKeyUsage, x509.ExtKeyUsageServerAuth) {
		return bad("the server certificate is not one for %s", c.Listen.Addr())
	}
	if c.ClientCA == nil || !c.ClientCA.IsCA || !c.ClientCA.BasicConstraintsValid {
		return bad("the client CA is missing or not a CA")
	}
	roots := x509.NewCertPool()
	roots.AddCert(c.ClientCA)
	s.tls = &tls.Config{
		MinVersion:             tls.VersionTLS13,
		Certificates:           []tls.Certificate{c.Certificate},
		ClientAuth:             tls.RequireAndVerifyClientCert,
		ClientCAs:              roots,
		SessionTicketsDisabled: true, // every connection proves its certificate
		Time:                   func() time.Time { return s.now() },
		VerifyConnection:       s.verifyWorker,
	}
	return s, nil
}

// hostOnly is the rule for nfs_listen: a plain private address. That it is on
// a host-only link is the operator's part.
func hostOnly(a netip.Addr) bool {
	return a.IsValid() && a.Zone() == "" && !a.Is4In6() && (a.IsPrivate() || a.IsLoopback() && testLoopback)
}

var errWorker = errors.New("csihostapi: not the colocated worker's node service certificate")

// verifyWorker runs in the handshake, after the chain was verified and before
// any request byte is read.
func (s *Server) verifyWorker(cs tls.ConnectionState) error {
	if len(cs.VerifiedChains) == 0 || len(cs.PeerCertificates) == 0 {
		return errWorker
	}
	c := cs.PeerCertificates[0]
	if c.IsCA || len(c.URIs) != 1 || c.URIs[0].String() != s.identity ||
		len(c.DNSNames)+len(c.IPAddresses)+len(c.EmailAddresses) != 0 ||
		len(c.ExtKeyUsage) != 1 || c.ExtKeyUsage[0] != x509.ExtKeyUsageClientAuth || len(c.UnknownExtKeyUsage) != 0 {
		return errWorker
	}
	return nil
}

// valid reports whether one verified chain is still valid now. The handshake
// checked it once, but a connection can outlive its certificate.
func (s *Server) valid(cs tls.ConnectionState) bool {
	now := s.now()
	return slices.ContainsFunc(cs.VerifiedChains, func(chain []*x509.Certificate) bool {
		return !slices.ContainsFunc(chain, func(c *x509.Certificate) bool { return now.Before(c.NotBefore) || now.After(c.NotAfter) })
	})
}

func (s *Server) event(r secevent.Reason, o Operation, volume csirecord.ID) {
	s.c.SecurityEvents.Emit(secevent.Event{Reason: r, Cluster: fsapi.UUID(s.c.Cluster), Volume: fsapi.UUID(volume), Kind: o.number()})
}
