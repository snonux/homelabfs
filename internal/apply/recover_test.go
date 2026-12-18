package apply

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/index"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// osRoot is a fresh private os root and its host path.
func osRoot(t *testing.T) (storage.Filesystem, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	r, err := vfs.NewOS(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	return r, dir
}

type reuseRoots struct {
	data, journal, progress storage.Filesystem
	dataDir                 string
}

func newReuseRoots(t *testing.T) reuseRoots {
	d, dir := osRoot(t)
	j, _ := osRoot(t)
	p, _ := osRoot(t)
	return reuseRoots{d, j, p, dir}
}

func reuseFixture(t *testing.T) *fixture {
	f := newFixture(t, "os")
	f.config.Storage.Reuse = true
	f.config.Storage.IntervalBytes = 4096 // cuts within the history
	return f
}

func (f *fixture) recover(r reuseRoots) (Result, error) {
	return Recover(f.t.Context(), r.data, r.journal, r.progress, f.reader(), f.selection, f.config)
}

// TestRecoverReusesTheKeptStore (S5, R1-R9): a store kept by a replay
// with Reuse on is reused by Recover: after a clean stop with no suffix,
// and after more history was journaled (the suffix is redone in one
// layer and committed once). The result equals a full replay's.
func TestRecoverReusesTheKeptStore(t *testing.T) {
	f := reuseFixture(t)
	f.history()
	r := newReuseRoots(t)
	first, err := f.replay(r.data, r.journal, r.progress, f.config)
	if err != nil {
		t.Fatal(err)
	}
	if err = first.Store.Close(); err != nil {
		t.Fatal(err)
	}
	// Clean stop, empty suffix.
	again, err := f.recover(r)
	if err != nil {
		t.Fatalf("reuse after a clean stop: %v", err)
	}
	f.oracle(again.Store)
	if again.Slots != first.Slots || again.Applied != first.Applied {
		t.Fatalf("reuse slots %d applied %v, replay %d %v", again.Slots, again.Applied, first.Slots, first.Applied)
	}
	if err = again.Store.Close(); err != nil {
		t.Fatal(err)
	}
	c, _ := again.Store.Committed() // the clean record Close wrote
	// More history: a suffix of creates, writes (partial blocks) and a
	// truncate after the kept record.
	f.create("later", oid(30))
	f.write(oid(30), 0, []byte("suffix bytes"))
	f.write(oid(30), 3, []byte("XY"))
	f.write(oid(22), 1, []byte("partial"))
	f.truncate(oid(30), 5)
	third, err := f.recover(r)
	if err != nil {
		t.Fatalf("reuse with a suffix: %v", err)
	}
	f.oracle(third.Store)
	full, err := f.replay(fresh(t, "os", vfs.Config{}), fresh(t, "os", vfs.Config{}), fresh(t, "os", vfs.Config{}), func() Config { c := f.config; c.Workspace = uid(1001); return c }())
	if err != nil {
		t.Fatal(err)
	}
	if third.Slots != full.Slots || third.Applied != full.Applied || third.history.sum != full.history.sum {
		t.Fatal("reuse with a suffix differs from the full replay")
	}
	c3, _ := third.Store.Committed()
	if c3.Epoch != c.Epoch+1 || c3.Through.Slots != third.Slots {
		t.Fatalf("redo commit: epoch %d (kept %d), mark slots %d, want one commit at %d", c3.Epoch, c.Epoch, c3.Through.Slots, third.Slots)
	}
	// The reused store keeps serving: Advance works on it.
	f.write(oid(30), 0, []byte("after"))
	if err = third.Advance(f.t.Context(), f.reader(), f.selection); err != nil {
		t.Fatal(err)
	}
	f.oracle(third.Store)
	if err = third.Store.Close(); err != nil {
		t.Fatal(err)
	}
	fourth, err := f.recover(r)
	if err != nil {
		t.Fatal(err)
	}
	f.oracle(fourth.Store)
	_ = fourth.Store.Close()
}

// keptStore makes a kept store with Reuse on and closes it.
func keptStore(t *testing.T, f *fixture) reuseRoots {
	t.Helper()
	r := newReuseRoots(t)
	res, err := f.replay(r.data, r.journal, r.progress, f.config)
	if err != nil {
		t.Fatal(err)
	}
	if err = res.Store.Close(); err != nil {
		t.Fatal(err)
	}
	return r
}

// TestRecoverFallsBackOnMissingStaleCorrupt (S5, plan 6.2, K3): every
// checkpoint Recover cannot verify refuses with storage.ErrReuseRefused,
// leaves index.db unchanged, and yields no result (never a shorter
// history); the caller's full replay then serves the whole history.
func TestRecoverFallsBackOnMissingStaleCorrupt(t *testing.T) {
	cases := map[string]func(t *testing.T, f *fixture, r reuseRoots){
		"missing index": func(t *testing.T, _ *fixture, r reuseRoots) {
			if err := os.Remove(filepath.Join(r.dataDir, "index.db")); err != nil {
				t.Fatal(err)
			}
		},
		"empty data root": nil, // handled below: no store at all
		"corrupt record": func(t *testing.T, _ *fixture, r reuseRoots) {
			editIndex(t, r.dataDir, func(w index.Writer) error {
				raw, ok, err := w.Get(index.Meta, index.StateKey)
				if err != nil || !ok {
					return errors.New("no record")
				}
				raw[10] ^= 1 // the record's own CRC32C no longer matches
				return w.Put(index.Meta, index.StateKey, raw)
			})
		},
		"corrupt catalog": func(t *testing.T, _ *fixture, r reuseRoots) {
			editIndex(t, r.dataDir, func(w index.Writer) error {
				k := index.AllocationKey(oid(22).Allocation)
				raw, ok, err := w.Get(index.Objects, k)
				if err != nil || !ok {
					return errors.New("no object record")
				}
				o, err := index.DecodeObject(raw)
				if err != nil {
					return err
				}
				o.Attr.Size += 7
				return w.Put(index.Objects, k, index.EncodeObject(o))
			})
		},
		"stale foreign record": func(t *testing.T, f *fixture, r reuseRoots) {
			// The index of another history of the same volume IDs.
			g := reuseFixture(t)
			g.create("other", oid(40))
			g.write(oid(40), 0, []byte("foreign"))
			g.write(oid(40), 0, []byte("foreign"))
			g.write(oid(40), 0, []byte("foreign"))
			o := keptStore(t, g)
			raw, err := os.ReadFile(filepath.Join(o.dataDir, "index.db"))
			if err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(filepath.Join(r.dataDir, "index.db"), raw, 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"record ahead of the journal": func(t *testing.T, f *fixture, r reuseRoots) {
			editIndex(t, r.dataDir, func(w index.Writer) error {
				raw, _, _ := w.Get(index.Meta, index.StateKey)
				c, err := index.DecodeCheckpoint(raw)
				if err != nil {
					return err
				}
				c.Through.Frame.Position.Sequence += 1000
				c.Applied = c.Through.Frame
				v, err := index.EncodeCheckpoint(c)
				if err != nil {
					return err
				}
				return w.Put(index.Meta, index.StateKey, v)
			})
		},
	}
	for name, damage := range cases {
		t.Run(name, func(t *testing.T) {
			f := reuseFixture(t)
			f.history()
			var r reuseRoots
			if damage == nil {
				r = newReuseRoots(t)
			} else {
				r = keptStore(t, f)
				damage(t, f, r)
			}
			before, _ := os.ReadFile(filepath.Join(r.dataDir, "index.db"))
			res, err := f.recover(r)
			if !errors.Is(err, storage.ErrReuseRefused) || res.Store != nil {
				t.Fatalf("Recover = %v, store %v: want a refusal", err, res.Store)
			}
			after, _ := os.ReadFile(filepath.Join(r.dataDir, "index.db"))
			if string(before) != string(after) {
				t.Fatal("a refused reuse changed index.db")
			}
			// The fallback: a full replay into fresh roots serves all of it.
			c := f.config
			c.Workspace = uid(1002)
			full, err := f.replay(fresh(t, "os", vfs.Config{}), fresh(t, "os", vfs.Config{}), fresh(t, "os", vfs.Config{}), c)
			if err != nil {
				t.Fatal(err)
			}
			f.oracle(full.Store)
			_ = full.Store.Close()
		})
	}
}

// TestRecoverRefusesWithoutSwitch: Recover is S5's path only.
func TestRecoverRefusesWithoutSwitch(t *testing.T) {
	f := newFixture(t, "os")
	r := newReuseRoots(t)
	if _, err := f.recover(r); !errors.Is(err, fsapi.Invalid) {
		t.Fatalf("Recover with Reuse off: %v", err)
	}
}

func editIndex(t *testing.T, dir string, fn func(index.Writer) error) {
	t.Helper()
	ix, err := index.OpenBolt(filepath.Join(dir, "index.db"), index.BoltOptions{Layout: index.V2})
	if err != nil {
		t.Fatal(err)
	}
	if err = ix.Update(fn); err != nil {
		t.Fatal(err)
	}
	if err = ix.Close(); err != nil {
		t.Fatal(err)
	}
}

var _ = context.Background
