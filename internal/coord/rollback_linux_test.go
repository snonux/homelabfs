//go:build linux

package coord

import (
	"errors"
	"os"
	"testing"
	"time"
)

// A real etcd that is put back to a copy of its directory from before L2.
func TestEtcdRollbackRestored(t *testing.T) {
	s := startEtcd(t)
	f := s.fixture(t)
	copied := func(to, from string) {
		t.Helper()
		if err := os.CopyFS(to, os.DirFS(from)); err != nil {
			t.Fatal(err)
		}
	}
	again := func(dir string) {
		t.Helper()
		s.config.Dir = dir
		s.serve(t)
		for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) { // until each client is connected again
			_, err1 := f.daemon.GetPolicy(t.Context())
			_, err2 := f.both.GetPolicy(t.Context())
			err := errors.Join(err1, err2)
			if err == nil {
				return
			}
			if time.Now().After(deadline) {
				t.Fatal(err)
			}
		}
	}
	testRollbackRestored(t, f, func() func() {
		kept := t.TempDir() + "/kept"
		s.stop()
		copied(kept, s.config.Dir)
		again(s.config.Dir)
		return func() {
			t.Helper()
			next := t.TempDir() + "/etcd"
			s.stop()
			copied(next, kept)
			again(next)
		}
	})
}

// What etcd itself allows: L2 needs a user with both roles. The operator alone and the controller alone write nothing of it, and
// the daemon does not even read it. A user who has a single right on these records is not one who writes nothing.
func TestEtcdRollbackRights(t *testing.T) {
	s := startEtcd(t)
	f := s.fixture(t)
	registered(t, f)
	req := planned(t, f, 41, 51)
	keys, revision := everything(t, s)
	for _, user := range []string{"operator", "controller", "daemon", "nobody"} {
		c := must[*Client](t)(NewEtcd(t.Context(), s.clientConfig(t, user, Operator, f.daemon.cluster)))
		_, err := c.BeginRollback(t.Context(), req)
		wants(t, "L2 of "+user, err, ErrDenied)
		_, err = c.GetRollback(t.Context(), id(41))
		if want := map[bool]error{true: ErrNotFound, false: ErrDenied}[user == "operator"]; !errors.Is(err, want) {
			t.Errorf("%s reads: %v", user, err)
		}
		_ = c.Close()
	}
	if k, r := everything(t, s); k != keys || r != revision {
		t.Fatalf("etcd has %d keys at revision %d, before %d at %d", k, r, keys, revision)
	}
	r := must[Rollback](t)(f.both.BeginRollback(t.Context(), req))
	must[Rollback](t)(f.both.CommitRollback(t.Context(), commitOf(r)))

	if err := f.daemon.CheckWritesNothing(t.Context(), id(5)); err != nil {
		t.Fatal(err)
	}
	permissions := must[[]Permission](t)(Permissions(f.daemon.cluster, Operator))
	for _, p := range permissions[len(permissions)-3:] {
		if _, err := s.root.RoleGrantPermission(t.Context(), "daemon-1", p.Start, p.End, 1); err != nil { // write alone
			t.Fatal(err)
		}
		wants(t, "a daemon that may write "+p.Start, f.daemon.CheckWritesNothing(t.Context(), id(5)), ErrMayWrite)
		if _, err := s.root.RoleRevokePermission(t.Context(), "daemon-1", p.Start, p.End); err != nil {
			t.Fatal(err)
		}
	}
}
