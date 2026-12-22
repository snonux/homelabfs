package fencebroker_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/filestore"
)

var errKilled = errors.New("broker killed")

// killer ends the broker process at one Put: before it, or after it took
// effect but before the broker learned so.
type killer struct {
	fencebroker.Store
	left  int // Puts before the kill; <0 never
	after bool
	puts  int
}

func (k *killer) Put(name string, data []byte) error {
	if k.left == 0 {
		if k.after {
			return errors.Join(errKilled, k.Store.Put(name, data))
		}
		return errKilled
	}
	k.left--
	k.puts++
	return k.Store.Put(name, data)
}

// newFileStore is an installed store.
func newFileStore(t *testing.T, allowlist []byte) string {
	t.Helper()
	base := filepath.Join(t.TempDir(), "store")
	for _, d := range []string{"", "ops", "guard", "attest", "audit"} {
		if err := os.Mkdir(filepath.Join(base, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(base, fencebroker.AllowlistPath), allowlist, 0o400); err != nil {
		t.Fatal(err)
	}
	return base
}

func openStore(t *testing.T, dir string) *filestore.Store {
	t.Helper()
	s, err := filestore.OpenUnprivileged(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// The broker is killed at every durable write, before and after it lands,
// and restarted over the same files: the same request ends in one verified
// attestation, and the stopped launch stays inhibited.
func TestBrokerOverFilesSurvivesAKillAtEveryWrite(t *testing.T) {
	r := fencebroker.NewStoreRig(t)
	clean := &killer{Store: openStore(t, newFileStore(t, r.Allowlist())), left: -1}
	if res, err := r.Start(clean).Submit(t.Context(), r.Request()); err != nil || res.Outcome != fencebroker.Completed {
		t.Fatalf("clean run: %+v %v", res, err)
	}
	if clean.puts < 8 {
		t.Fatalf("clean run has only %d writes", clean.puts)
	}
	for i := range clean.puts {
		for _, after := range []bool{false, true} {
			r := fencebroker.NewStoreRig(t)
			dir := newFileStore(t, r.Allowlist())
			s := openStore(t, dir)
			if _, err := r.Start(&killer{Store: s, left: i, after: after}).Submit(t.Context(), r.Request()); !errors.Is(err, errKilled) {
				t.Fatalf("kill at %d: %v", i, err)
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			s = openStore(t, dir)
			b := r.Start(s)
			res, err := b.Submit(t.Context(), r.Request())
			if err != nil || res.Outcome != fencebroker.Completed || r.Stops() > fencebroker.Attempts {
				t.Fatalf("kill at %d after=%v: %+v %v, %d stops", i, after, res, err, r.Stops())
			}
			if err := r.Verify(res); err != nil {
				t.Fatalf("kill at %d after=%v: %v", i, after, err)
			}
			if atts, err := s.List("attest/"); err != nil || len(atts) != 1 {
				t.Fatalf("kill at %d after=%v: attestations %q %v", i, after, atts, err)
			}
			vm, launch := r.Target()
			if _, err := fencebroker.ReadGuard(s, vm, launch); err != nil {
				t.Fatalf("kill at %d after=%v: guard %v", i, after, err)
			}
			if err := b.CheckLaunch(vm, launch); !errors.Is(err, fencebroker.ErrInhibited) {
				t.Fatalf("kill at %d after=%v: old launch %v", i, after, err)
			}
		}
	}
}
