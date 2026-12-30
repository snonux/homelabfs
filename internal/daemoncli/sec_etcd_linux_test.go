//go:build linux

package daemoncli

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"os"
	"strings"
	"testing"
	"time"

	"go.etcd.io/etcd/api/v3/authpb"
	pb "go.etcd.io/etcd/api/v3/etcdserverpb"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
)

// guarded turns the access control of etcd on. The user daemon has the role that coord.Permissions gives a daemon,
// and nothing else. The returned functions take that role away and give it back.
func (e *etcdMembers) guarded() (take, give func()) {
	e.t.Helper()
	server, ctx := e.servers[0].Server, e.t.Context()
	must := func(_ any, err error) {
		e.t.Helper()
		if err != nil {
			e.t.Fatal(err)
		}
	}
	for _, user := range []string{"root", "daemon"} {
		must(server.UserAdd(ctx, &pb.AuthUserAddRequest{Name: user, Options: &authpb.UserAddOptions{NoPassword: true}}))
		must(server.RoleAdd(ctx, &pb.AuthRoleAddRequest{Name: user}))
	}
	permissions, err := coord.Permissions(uuidN(1), coord.Daemon)
	must(nil, err)
	for _, p := range permissions {
		if p.Write {
			e.t.Fatalf("a daemon may write %s", p.Start)
		}
		must(server.AuthStore().RoleGrantPermission(&pb.AuthRoleGrantPermissionRequest{Name: "daemon", Perm: &authpb.Permission{PermType: authpb.READ, Key: []byte(p.Start), RangeEnd: []byte(p.End)}}))
	}
	give = func() {
		must(server.AuthStore().UserGrantRole(&pb.AuthUserGrantRoleRequest{User: "daemon", Role: "daemon"}))
	}
	must(server.UserGrantRole(ctx, &pb.AuthUserGrantRoleRequest{User: "root", Role: "root"}))
	give()
	must(server.AuthEnable(ctx, &pb.AuthEnableRequest{}))
	return func() {
		must(server.AuthStore().UserRevokeRole(&pb.AuthUserRevokeRoleRequest{Name: "daemon", Role: "daemon"}))
	}, give
}

// expired is an identity of name that ran out a minute ago.
func (p *etcdPKI) expired(t *testing.T, name string) (cert, key string) {
	t.Helper()
	p.serial++
	pub, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leaf := &x509.Certificate{SerialNumber: big.NewInt(p.serial), Subject: pkix.Name{CommonName: name}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(-time.Minute),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	der, err := x509.CreateCertificate(rand.Reader, leaf, p.root, pub, p.key)
	if err != nil {
		t.Fatal(err)
	}
	secret, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	return p.write(t, "expired.crt", "CERTIFICATE", der), p.write(t, "expired.key", "PRIVATE KEY", secret)
}

// SEC08: a daemon starts while etcd refuses it, as its certificate has run out or its role is gone, and is held. In
// the meantime the volume may have been fenced away: etcd has a later grant. After the repair the daemon reads the
// grant before it does anything: without a later one it installs its authority, with one it never does.
func TestSEC08RepairSkipsNoFence(t *testing.T) {
	for _, broken := range []string{"certificate", "role"} {
		for _, fenced := range []bool{false, true} {
			t.Run(broken+map[bool]string{false: "", true: ", fenced"}[fenced], func(t *testing.T) {
				e := startEtcdMembers(t, 1)
				revision := watchPolicy(t, e)
				take, give := e.guarded()
				s := newServeCluster(t)
				set := takeoverKeys(t, e.pki, e.endpoints...)
				_, good, goodKey := e.pki.client(t)
				cert, key := good, goodKey
				if broken == "certificate" {
					cert, key = e.pki.expired(t, "daemon")
				} else {
					take()
				}
				opts := takeoverOptions()
				opts.grants = nil // the daemon's own client
				serve, _ := runSolo(t, s, 0, opts, func(c *Config) { set(c); c.AllOriginEtcdCert, c.AllOriginEtcdKey = cert, key })
				s.serves[0] = serve
				soloAuthority(t, s, 0)
				awaitHeld(t, s.configs[0], "refused by etcd", func(h *admin.NotInstalled) bool {
					return h != nil && h.Reason == normalnode.HeldStartupFloor && h.Floor == normalnode.FloorDenied && (broken == "role" || strings.Contains(h.LastError, "certificate"))
				})
				if fenced {
					cert, key := e.pki.identity(t, "root", false)
					root, err := coord.NewEtcd(t.Context(), coord.EtcdConfig{Cluster: uuidN(1), Capability: coord.Controller, Endpoints: e.endpoints, CAFile: e.pki.ca, CertFile: cert, KeyFile: key,
						DialTimeout: 5 * time.Second, RequestTimeout: 5 * time.Second})
					if err != nil {
						t.Fatal(err)
					}
					defer func() { _ = root.Close() }()
					activate(t, root, 60, revision, record.Hash{0xb2})
				}
				if serve.node.Replication().Installed() {
					t.Fatal("installed while etcd refuses it")
				}
				if broken == "role" {
					give()
				} else {
					for from, to := range map[string]string{good: cert, goodKey: key} {
						raw, err := os.ReadFile(from)
						if err != nil {
							t.Fatal(err)
						}
						if err := os.WriteFile(to, raw, 0o600); err != nil {
							t.Fatal(err)
						}
					}
				}
				if !fenced {
					awaitHeld(t, s.configs[0], "repaired", func(h *admin.NotInstalled) bool { return h == nil })
					return
				}
				closed := func(h *admin.NotInstalled) bool { return h != nil && h.Reason == normalnode.HeldClosed }
				awaitHeld(t, s.configs[0], "repaired and fenced", closed)
				time.Sleep(20 * opts.tick)
				if h := notInstalled(t, s.configs[0]); !closed(h) || serve.node.Replication().Installed() {
					t.Fatalf("it serves behind the fence: %+v", h)
				}
				if installed, err := serve.node.InstallAuthority(); installed || err == nil {
					t.Fatalf("asked to install: %v, %v", installed, err)
				}
			})
		}
	}
}
