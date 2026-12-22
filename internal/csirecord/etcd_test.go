//go:build linux

package csirecord

import (
	"net"
	"net/url"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	clientv3 "go.etcd.io/etcd/client/v3"
	"go.etcd.io/etcd/server/v3/embed"
)

// startEtcd runs a disposable etcd on loopback with RBAC on. It returns an
// admin client and a client of one user that holds only ClaimPermissions.
// The TLS that a deployment needs is the caller's part and is tested in coord.
func startEtcd(t *testing.T) (admin, publisher *clientv3.Client) {
	t.Helper()
	cfg := embed.NewConfig()
	cfg.Dir = t.TempDir()
	cfg.LogLevel = "error"
	cfg.LogOutputs = []string{"stderr"}
	cfg.ListenClientUrls = []url.URL{unusedURL(t)}
	cfg.AdvertiseClientUrls = cfg.ListenClientUrls
	cfg.ListenPeerUrls = []url.URL{unusedURL(t)}
	cfg.AdvertisePeerUrls = cfg.ListenPeerUrls
	cfg.InitialCluster = cfg.InitialClusterFromName(cfg.Name)
	server, err := embed.StartEtcd(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(server.Close)
	select {
	case <-server.Server.ReadyNotify():
	case <-time.After(15 * time.Second):
		t.Fatal("embedded etcd start timeout")
	}
	connect := func(user string) *clientv3.Client {
		c := clientv3.Config{Endpoints: []string{cfg.ListenClientUrls[0].String()}, DialTimeout: 5 * time.Second}
		if user != "" {
			c.Username, c.Password = user, "synthetic"
		}
		client, err := clientv3.New(c)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = client.Close() })
		return client
	}
	setup := connect("")
	permissions, err := ClaimPermissions(testCluster)
	if err != nil {
		t.Fatal(err)
	}
	for _, user := range []string{"root", "publisher"} {
		if _, err := setup.RoleAdd(t.Context(), user); err != nil {
			t.Fatal(err)
		}
		if _, err := setup.UserAdd(t.Context(), user, "synthetic"); err != nil {
			t.Fatal(err)
		}
		if _, err := setup.UserGrantRole(t.Context(), user, user); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range permissions {
		if _, err := setup.RoleGrantPermission(t.Context(), "publisher", p.Start, p.End, clientv3.PermissionType(clientv3.PermReadWrite)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := setup.AuthEnable(t.Context()); err != nil {
		t.Fatal(err)
	}
	return connect("root"), connect("publisher")
}

func unusedURL(t *testing.T) url.URL {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	return url.URL{Scheme: "http", Host: listener.Addr().String()}
}

func etcdClaims(t *testing.T, client *clientv3.Client, cluster ID) *EtcdClaims {
	t.Helper()
	c, err := NewEtcdClaims(client, cluster, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestEtcdClaimContract(t *testing.T) {
	admin, publisher := startEtcd(t)
	claims := etcdClaims(t, publisher, testCluster)
	key := claimPrefix(testCluster) + volA.String()
	runClaimContract(t, func(t *testing.T) ClaimStore {
		if _, err := admin.Delete(t.Context(), key); err != nil {
			t.Fatal(err)
		}
		return claims
	})

	t.Run("StoredBytes", func(t *testing.T) {
		if _, err := admin.Put(t.Context(), key, goldenClaim); err != nil {
			t.Fatal(err)
		}
		if c := mustClaim(t, claims, volA); c.Stage != 3 {
			t.Fatalf("claim: %+v", c)
		}
		if _, err := admin.Put(t.Context(), key, goldenClaim+" "); err != nil {
			t.Fatal(err)
		}
		_, err := ReadClaim(t.Context(), claims, volA)
		want(t, err, ErrCorrupt, "noncanonical value")
	})
	t.Run("RBAC", func(t *testing.T) {
		foreign := etcdClaims(t, publisher, tid(99))
		_, err := ReadClaim(t.Context(), foreign, volA)
		want(t, err, coord.ErrDenied, "other cluster read")
		want(t, ProvisionClaim(t.Context(), foreign, volA), coord.ErrDenied, "other cluster write")
		root := strings.TrimSuffix(claimPrefix(testCluster), "claims/")
		for _, name := range []string{"policy", "grants/x", "transitions/x", "reservations/x", "activations/x", "configurations/x", "claims"} {
			if _, err := publisher.Put(t.Context(), root+name, "forbidden"); err == nil {
				t.Fatalf("publisher wrote %s", name)
			}
		}
	})
	t.Run("Unavailable", func(t *testing.T) {
		gone, err := clientv3.New(clientv3.Config{Endpoints: []string{"http://127.0.0.1:1"}, DialTimeout: 100 * time.Millisecond})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = gone.Close() })
		c, err := NewEtcdClaims(gone, testCluster, 100*time.Millisecond)
		want(t, err, nil, "configure")
		_, err = ReadClaim(t.Context(), c, volA)
		want(t, err, coord.ErrUnavailable, "read")
	})
}

// The claim range must share the coordination root and touch no coord range.
func TestClaimRangeIsSeparate(t *testing.T) {
	mine, err := ClaimPermissions(testCluster)
	if err != nil || len(mine) != 1 {
		t.Fatal(mine, err)
	}
	for _, capability := range []coord.Capability{coord.Daemon, coord.Controller, coord.Operator} {
		theirs, err := coord.Permissions(fsapi.UUID(testCluster), capability)
		if err != nil {
			t.Fatal(err)
		}
		if root := strings.TrimSuffix(theirs[0].Start, "policy"); mine[0].Start != root+"claims/" {
			t.Fatalf("claim range %q outside root %q", mine[0].Start, root)
		}
		for _, p := range theirs {
			end := p.End
			if end == "" {
				end = p.Start + "\x00"
			}
			if p.Start < mine[0].End && mine[0].Start < end {
				t.Fatalf("claim range overlaps %+v", p)
			}
		}
	}
}
