//go:build linux

package coord

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"strings"
	"testing"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"
)

// SEC08 (task pr3; docs/Security.md): what Permissions gives each role, asked of a real etcd by the bare client,
// so without the guard of Client. replication-serve has the Daemon role alone. What a role does not list it can
// neither read nor write nor delete, not inside a transaction either, and no role may change users and roles.
func TestSEC08WhatEachRoleMayDo(t *testing.T) {
	server := startEtcd(t)
	f := server.fixture(t)
	ctx := t.Context()
	p := f.daemon.prefix
	const none, reads, writes = 0, 1, 2
	keys := map[string][3]int{ // of the operator, the controller and the daemon
		p + "policy":                                   {writes, reads, reads},
		f.daemon.grantKey(id(5)):                       {reads, writes, reads},
		p + "configurations/" + id(7).String():         {none, writes, none},
		f.daemon.attemptKey(id(40)):                    {reads, writes, reads},
		f.daemon.reservationKey(id(5)):                 {reads, writes, reads},
		f.daemon.activationKey(id(5)):                  {reads, writes, reads},
		f.daemon.lossKey(id(40)):                       {writes, none, none},
		f.daemon.committedKey(id(40)):                  {writes, none, none},
		f.daemon.generationKey(id(6)):                  {writes, none, none},
		f.daemon.serialKey():                           {writes, none, none},
		p + "claims/" + id(5).String():                 {none, none, none}, // csirecord.ClaimPermissions'
		p + "policy-sibling":                           {none, none, none},
		p:                                              {none, none, none},
		keyPrefix(id(99)) + "policy":                   {none, none, none},
		keyPrefix(id(99)) + "grants/" + id(5).String(): {none, none, none},
	}
	for i, c := range []*Client{f.operator, f.controller, f.daemon} {
		role, bare := []string{"operator", "controller", "daemon"}[i], c.store.(*etcdBackend).client
		for key, may := range keys {
			_, read := bare.Get(ctx, key)
			_, put := bare.Put(ctx, key, "x")
			_, inside := bare.Txn(ctx).Then(clientv3.OpGet(p+"policy"), clientv3.OpPut(key, "x")).Commit()
			_, gone := bare.Delete(ctx, key)
			if (read == nil) != (may[i] >= reads) {
				t.Errorf("%s reads %s: %v", role, key, read)
			}
			for how, err := range map[string]error{"writes": put, "in a transaction writes": inside, "deletes": gone} {
				if (err == nil) != (may[i] == writes) {
					t.Errorf("%s %s %s: %v", role, how, key, err)
				}
			}
		}
		if _, err := bare.Get(ctx, p, clientv3.WithPrefix()); err == nil {
			t.Errorf("%s reads the whole root", role)
		}
		_, grant := bare.RoleGrantPermission(ctx, role+"-1", p, clientv3.GetPrefixRangeEnd(p), clientv3.PermissionType(clientv3.PermReadWrite))
		_, become := bare.UserGrantRole(ctx, role, "root")
		_, user := bare.UserAdd(ctx, "another", "synthetic")
		_, off := bare.AuthDisable(ctx)
		for what, err := range map[string]error{"widens its role": grant, "becomes root": become, "adds a user": user, "turns the access control off": off} {
			if err == nil {
				t.Errorf("%s %s", role, what)
			}
		}
	}
}

// SEC08: a connection that lives. The daemon's role is taken away: its next read and its watch say DENIED, over the
// same connection, and its read is answered again once the role is back. Its certificate runs out: the connection
// goes on (expiry is no fence, docs/Security.md), but no new one is made, until the certificate is renewed.
func TestSEC08RoleAndCertificateOfAnOpenConnection(t *testing.T) {
	server := startEtcd(t)
	f := server.fixture(t)
	ctx := t.Context()
	snapshot, err := f.operator.PutPolicy(ctx, 0, policy(f.operator.cluster))
	if err != nil {
		t.Fatal(err)
	}
	config := server.clientConfig(t, "daemon", Daemon, f.daemon.cluster)
	config.Quiet = true
	ends := time.Now().Add(5 * time.Second)
	config.CertFile, config.KeyFile = server.pki.until(t, "daemon", ends)
	open := func() *Client {
		t.Helper()
		c, err := NewEtcd(ctx, config)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		return c
	}
	live := open()
	if _, err := live.GetPolicy(ctx); err != nil {
		t.Fatal(err)
	}
	watched, err := live.WatchPolicy(ctx, snapshot.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := server.root.UserRevokeRole(ctx, "daemon", "daemon-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := live.GetPolicy(ctx); !errors.Is(err, ErrDenied) {
		t.Fatalf("without its role: %v", err)
	}
	if _, err := live.GetGrant(ctx, id(5)); !errors.Is(err, ErrDenied) {
		t.Fatalf("the grant without its role: %v", err)
	}
	late, err := live.WatchPolicy(ctx, snapshot.Revision) // etcd words this denial in another way
	if err != nil {
		t.Fatal(err)
	}
	for which, events := range map[string]<-chan Event{"that ran": watched, "that begins": late} {
		select {
		case e := <-events:
			if !errors.Is(e.Err, ErrDenied) {
				t.Fatalf("the watch %s without its role: %v", which, e.Err)
			}
		case <-time.After(20 * time.Second):
			t.Fatalf("the watch %s does not tell", which)
		}
	}
	if _, err := server.root.UserGrantRole(ctx, "daemon", "daemon-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := live.GetPolicy(ctx); err != nil {
		t.Fatalf("with its role again: %v", err)
	}

	time.Sleep(time.Until(ends) + 1500*time.Millisecond)
	if _, err := live.GetPolicy(ctx); err != nil {
		t.Fatalf("the connection of before: %v", err)
	}
	if _, err := open().GetPolicy(ctx); !errors.Is(err, ErrUnavailable) || !strings.Contains(err.Error(), "certificate") {
		t.Fatalf("a new connection with the expired certificate: %v", err)
	}
	config.CertFile, config.KeyFile = server.pki.certificate(t, "daemon", false)
	if s, err := open().GetPolicy(ctx); err != nil || s.Revision != snapshot.Revision {
		t.Fatalf("with a new certificate: %+v, %v", s, err)
	}
}

// until is a client certificate of name that runs out at end.
func (p *testPKI) until(t *testing.T, name string, end time.Time) (cert, key string) {
	t.Helper()
	p.serial++
	pub, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leaf := &x509.Certificate{SerialNumber: big.NewInt(p.serial), Subject: pkix.Name{CommonName: name}, NotBefore: time.Now().Add(-time.Hour), NotAfter: end,
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	der, err := x509.CreateCertificate(rand.Reader, leaf, p.root, pub, p.key)
	if err != nil {
		t.Fatal(err)
	}
	secret, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	cert, key = p.dir+"/until.crt", p.dir+"/until.key"
	if err := errors.Join(os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600),
		os.WriteFile(key, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: secret}), 0o600)); err != nil {
		t.Fatal(err)
	}
	return cert, key
}
