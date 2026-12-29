//go:build linux

package coord

import (
	"errors"
	"testing"

	clientv3 "go.etcd.io/etcd/client/v3"
)

// everything is every key that etcd has, and its revision.
func everything(t *testing.T, s *testEtcd) (int, int64) {
	t.Helper()
	r, err := s.root.Get(t.Context(), "/", clientv3.WithPrefix())
	if err != nil {
		t.Fatal(err)
	}
	return len(r.Kvs), r.Header.Revision
}

// Only the certificate of a controller passes, whatever its client calls itself, and etcd is as before.
func TestCheckControllerAsksEtcd(t *testing.T) {
	s := startEtcd(t)
	f := s.fixture(t)
	for _, policyThere := range []bool{false, true} {
		if policyThere {
			if _, err := f.operator.PutPolicy(t.Context(), 0, policy(f.operator.cluster)); err != nil {
				t.Fatal(err)
			}
		}
		keys, revision := everything(t, s)
		for user, allowed := range map[string]bool{"controller": true, "daemon": false, "operator": false, "nobody": false} {
			c, err := NewEtcd(t.Context(), s.clientConfig(t, user, Controller, f.daemon.cluster))
			if err != nil {
				t.Fatal(err)
			}
			if err := c.CheckController(t.Context(), id(5)); allowed && err != nil || !allowed && !errors.Is(err, ErrDenied) {
				t.Errorf("%s, with a policy %t: %v", user, policyThere, err)
			}
			_ = c.Close()
		}
		if k, r := everything(t, s); k != keys || r != revision {
			t.Fatalf("etcd has %d keys at revision %d, before %d at %d", k, r, keys, revision)
		}
	}
	if err := f.daemon.CheckController(t.Context(), id(5)); !errors.Is(err, ErrDenied) {
		t.Errorf("the client of a daemon: %v", err)
	}
}

// A user that lacks one of the rights is refused, whichever it is.
func TestCheckControllerNeedsEveryRight(t *testing.T) {
	s := startEtcd(t)
	f := s.fixture(t)
	permissions, err := Permissions(f.daemon.cluster, Controller)
	if err != nil {
		t.Fatal(err)
	}
	c, err := NewEtcd(t.Context(), s.clientConfig(t, "controller", Controller, f.daemon.cluster))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	for _, p := range permissions {
		give := func(typ clientv3.PermissionType) {
			t.Helper()
			if _, err := s.root.RoleGrantPermission(t.Context(), "controller-1", p.Start, p.End, typ); err != nil {
				t.Fatal(err)
			}
		}
		if !p.Write {
			continue
		}
		give(clientv3.PermissionType(clientv3.PermRead))
		if err := c.CheckController(t.Context(), id(5)); !errors.Is(err, ErrDenied) {
			t.Errorf("without the right to write %s: %v", p.Start, err)
		}
		give(clientv3.PermissionType(clientv3.PermReadWrite))
		if err := c.CheckController(t.Context(), id(5)); err != nil {
			t.Errorf("with it again: %v", err)
		}
	}
}

// Only etcd's own refusal of every key counts for the certificate of a daemon: one right is too many, and an etcd without
// access control refuses nothing. Nothing is written.
func TestCheckWritesNothingAsksEtcd(t *testing.T) {
	s := startEtcd(t)
	f := s.fixture(t)
	keys, revision := everything(t, s)
	check := func(what string, want error) {
		t.Helper()
		if err := f.daemon.CheckWritesNothing(t.Context(), id(5)); !errors.Is(err, want) {
			t.Errorf("%s: %v", what, err)
		}
	}
	check("the rights of a daemon", nil)
	daemons, err := Permissions(f.daemon.cluster, Daemon)
	if err != nil {
		t.Fatal(err)
	}
	for _, capability := range []Capability{Controller, Operator} {
		permissions, err := Permissions(f.daemon.cluster, capability)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range permissions {
			if !p.Write {
				continue
			}
			if _, err := s.root.RoleGrantPermission(t.Context(), "daemon-1", p.Start, p.End, clientv3.PermissionType(clientv3.PermReadWrite)); err != nil {
				t.Fatal(err)
			}
			check("with "+p.Start, ErrMayWrite)
			if _, err := s.root.RoleRevokePermission(t.Context(), "daemon-1", p.Start, p.End); err != nil {
				t.Fatal(err)
			}
			for _, own := range daemons { // the policy is one that it may read
				if _, err := s.root.RoleGrantPermission(t.Context(), "daemon-1", own.Start, own.End, clientv3.PermissionType(clientv3.PermRead)); err != nil {
					t.Fatal(err)
				}
			}
			check("without "+p.Start, nil)
		}
	}
	if _, err := s.root.AuthDisable(t.Context()); err != nil {
		t.Fatal(err)
	}
	check("no access control", ErrMayWrite)
	if k, r := everything(t, s); k != keys || r != revision {
		t.Fatalf("etcd has %d keys at revision %d, before %d at %d", k, r, keys, revision)
	}
}

// The etcd of the simulation says the same.
func TestCheckControllerInMemory(t *testing.T) {
	m, err := NewMemory(id(1))
	if err != nil {
		t.Fatal(err)
	}
	before := m.revision
	for capability, want := range map[Capability]error{Daemon: ErrDenied, Operator: ErrDenied, Controller: nil} {
		c, err := m.Connect(capability)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.CheckController(t.Context(), id(5)); !errors.Is(err, want) {
			t.Errorf("%v: %v", capability, err)
		}
	}
	if len(m.values) != 0 || m.revision != before {
		t.Fatalf("something was written: %v", m.values)
	}
	c, err := m.Connect(Controller)
	if err != nil {
		t.Fatal(err)
	}
	c.SetPartition(true)
	if err := c.CheckController(t.Context(), id(5)); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("away: %v", err)
	}
}
