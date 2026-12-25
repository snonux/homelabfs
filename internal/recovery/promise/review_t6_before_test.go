package promise

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"go.etcd.io/etcd/api/v3/etcdserverpb"
	"go.etcd.io/etcd/api/v3/v3rpc/rpctypes"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"
)

// Review of ad5-t6-before, 6626ca5e (fourth part of REVIEW-ad5-t5-2.md on ad5-review-t5-2): the errors that the real etcd client gives
// for the replies of a member. A test named "Shows" passes while its finding is open.

// member is an etcd member that gives one reply to every read.
type member struct {
	etcdserverpb.UnimplementedKVServer
	reply error
}

func (m *member) Range(context.Context, *etcdserverpb.RangeRequest) (*etcdserverpb.RangeResponse, error) {
	if m.reply != nil {
		return nil, m.reply
	}
	return &etcdserverpb.RangeResponse{Header: &etcdserverpb.ResponseHeader{Revision: 1}}, nil
}

type authorityOf struct {
	cert *x509.Certificate
	key  ed25519.PrivateKey
	pem  []byte
}

func newAuthority(t *testing.T) authorityOf {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	c := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, c, c, pub, key)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return authorityOf{parsed, key, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})}
}

func (a authorityOf) issue(t *testing.T) (certificate, key []byte) {
	t.Helper()
	pub, k, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	c := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "daemon"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}}
	der, err := x509.CreateCertificate(rand.Reader, c, a.cert, pub, a.key)
	if err != nil {
		t.Fatal(err)
	}
	pk, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pk})
}

// serve starts a member that takes client certificates of clients.
func serve(t *testing.T, own, clients authorityOf, m *member) string {
	t.Helper()
	c, k := own.issue(t)
	pair, err := tls.X509KeyPair(c, k)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(clients.cert)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := grpc.NewServer(grpc.Creds(credentials.NewTLS(&tls.Config{Certificates: []tls.Certificate{pair}, ClientCAs: pool, ClientAuth: tls.RequireAndVerifyClientCert, MinVersion: tls.VersionTLS13})))
	etcdserverpb.RegisterKVServer(s, m)
	go func() { _ = s.Serve(l) }()
	t.Cleanup(s.Stop)
	return "https://" + l.Addr().String()
}

func away(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	return "https://" + l.Addr().String()
}

func reader(t *testing.T, own authorityOf, quiet bool, endpoints ...string) *coord.Client {
	t.Helper()
	dir := t.TempDir()
	c, k := own.issue(t)
	for name, b := range map[string][]byte{"ca": own.pem, "cert": c, "key": k} {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	client, err := coord.NewEtcd(t.Context(), coord.EtcdConfig{Cluster: fsapi.UUID(cfg.Cluster), Capability: coord.Daemon, Endpoints: endpoints, Quiet: quiet,
		CAFile: filepath.Join(dir, "ca"), CertFile: filepath.Join(dir, "cert"), KeyFile: filepath.Join(dir, "key"), DialTimeout: 700 * time.Millisecond, RequestTimeout: 700 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func startupError(t *testing.T, g GrantReader) (StartupState, error) {
	t.Helper()
	s, err := Open(t.Context(), newSim(t, 0, 1), cfg)
	if err != nil {
		t.Fatal(err)
	}
	return s.Startup(t.Context(), l1, nil, g)
}

// Finding 9. A refused certificate has a name in grantError, but GetGrant never gives it: only the read of the etcd watch adds
// the cause. So a node whose certificate every member refuses waits for ever, as before.
func TestReviewT6ShowsARefusedCertificateIsStillAWait(t *testing.T) {
	own, other := newAuthority(t), newAuthority(t)
	refusing := serve(t, own, other, &member{})
	for name, endpoints := range map[string][]string{"every member refuses": {refusing}, "one refuses, two are away": {refusing, away(t), away(t)}} {
		for _, quiet := range []bool{true, false} {
			c := reader(t, own, quiet, endpoints...)
			_, seen := c.Observe(t.Context(), l1.Volume)
			st, err := startupError(t, c)
			t.Logf("%s, quiet %v: Startup %d, %v; the watch's read: %v", name, quiet, st, err, seen)
			if st != StartupWaiting || err != nil {
				t.Errorf("%s: cured? turn this test round", name)
			}
			if quiet && !errors.As(seen, new(coord.RefusedTLS)) {
				t.Errorf("%s: the member did not refuse: %v", name, seen)
			}
		}
	}
	// One member refuses and another answers: the read works, whatever is remembered of the first.
	c := reader(t, own, true, refusing, serve(t, own, own, &member{}))
	if st, err := startupError(t, c); st != StartupReady || err != nil {
		t.Errorf("one good member: %d, %v", st, err)
	}
}

// Finding 10. What a member replies, as the store names it.
func TestReviewT6ShowsRepliesThatAreTakenForAWait(t *testing.T) {
	own := newAuthority(t)
	for name, c := range map[string]struct {
		reply error
		named error // what the store says; nil is a wait
		pass  bool  // it passes by itself
	}{
		"no leader":          {rpctypes.ErrGRPCNoLeader, nil, true},
		"timeout":            {rpctypes.ErrGRPCTimeout, nil, true},
		"old auth revision":  {rpctypes.ErrGRPCAuthOldRevision, nil, true},
		"permission denied":  {rpctypes.ErrGRPCPermissionDenied, ErrGrantDenied, false},
		"auth failed":        {rpctypes.ErrGRPCAuthFailed, ErrGrantDenied, false},
		"no user name":       {rpctypes.ErrGRPCUserEmpty, nil, false},
		"user not found":     {rpctypes.ErrGRPCUserNotFound, nil, false},
		"corrupt member":     {rpctypes.ErrGRPCCorrupt, nil, false},
		"data loss":          {status.Error(codes.DataLoss, "x"), nil, false},
		"not an etcd at all": {status.Error(codes.Unimplemented, "x"), nil, false},
	} {
		st, err := startupError(t, reader(t, own, true, serve(t, own, own, &member{reply: c.reply})))
		if st != StartupWaiting || !errors.Is(err, c.named) {
			t.Errorf("%s: %d, %v; cured? turn this test round", name, st, err)
		}
		if err == nil && !c.pass {
			t.Logf("%s: a wait, although a person must look", name)
		}
	}
}
