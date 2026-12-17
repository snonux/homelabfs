//go:build linux

package daemoncli

import (
	"crypto/tls"
	"errors"
	"net"
	"net/url"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"go.etcd.io/etcd/client/pkg/v3/transport"
	"go.etcd.io/etcd/server/v3/embed"
)

// startEmbeddedEtcd starts a one-member etcd that requires client
// certificates of p's CA (no RBAC: no grant is stored, so every grant read
// answers not found) and returns its client endpoint.
func startEmbeddedEtcd(t *testing.T, p *etcdPKI) string {
	t.Helper()
	cert, key := p.identity(t, "server", true)
	free := func(scheme string) url.URL {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		u := url.URL{Scheme: scheme, Host: l.Addr().String()}
		if err := l.Close(); err != nil {
			t.Fatal(err)
		}
		return u
	}
	cfg := embed.NewConfig()
	cfg.Dir = t.TempDir()
	cfg.LogLevel, cfg.Logger, cfg.LogOutputs = "error", "zap", []string{"stderr"}
	cfg.ListenClientUrls = []url.URL{free("https")}
	cfg.AdvertiseClientUrls = cfg.ListenClientUrls
	cfg.ListenPeerUrls = []url.URL{free("http")}
	cfg.AdvertisePeerUrls = cfg.ListenPeerUrls
	cfg.InitialCluster = cfg.InitialClusterFromName(cfg.Name)
	cfg.ClientTLSInfo = transport.TLSInfo{CertFile: cert, KeyFile: key, TrustedCAFile: p.ca, ClientCertAuth: true, MinVersion: tls.VersionTLS13}
	server, err := embed.StartEtcd(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	t.Cleanup(func() { once.Do(server.Close) })
	select {
	case <-server.Server.ReadyNotify():
	case <-time.After(15 * time.Second):
		t.Fatal("embedded etcd start timeout")
	}
	return cfg.ListenClientUrls[0].String()
}

// The grant client reaches the promise floor: against a reachable etcd
// holding no grant for the volume, the startup floor completes and the
// authority installs, where a missing reader (review round 1's mutant
// "Grants: nil") leaves it WAITING and refuses the install.
func TestServeEtcdGrantClientInstalls(t *testing.T) {
	p := newEtcdPKI(t)
	endpoint := startEmbeddedEtcd(t, p)
	ca, cert, key := p.client(t)
	s := newServeCluster(t)
	serve := startSolo(t, s, 0, defaultServeOptions, etcdKeys(endpoint, ca, cert, key))
	soloAuthority(t, s, 0)
	if installed, err := serve.node.InstallAuthority(); !installed || err != nil {
		t.Fatalf("install with a reachable etcd: %v %v", installed, err)
	}
	if serve.node.Replication() == nil || serve.node.Promises() == nil {
		t.Fatal("no replication or promise store")
	}
}

// run closes the grant client: a grant read through it answers not found
// while the daemon runs and fails once run has returned.
func TestServeRunClosesGrantClient(t *testing.T) {
	p := newEtcdPKI(t)
	endpoint := startEmbeddedEtcd(t, p)
	ca, cert, key := p.client(t)
	s := newServeCluster(t)
	opts := serveOptions{timeout: time.Second, tick: 20 * time.Millisecond, maxBackoff: 100 * time.Millisecond, etcdTimeout: 2 * time.Second}
	serve, stop := runSolo(t, s, 0, opts, etcdKeys(endpoint, ca, cert, key))
	if _, err := serve.grants.GetGrant(t.Context(), uuidN(7)); !errors.Is(err, coord.ErrNotFound) {
		t.Fatalf("grant read while running: %v", err)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if _, err := serve.grants.GetGrant(t.Context(), uuidN(7)); err == nil || errors.Is(err, coord.ErrNotFound) {
		t.Fatalf("grant read after run returned: %v", err)
	}
}
