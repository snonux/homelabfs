package launchguard

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/filestore"
)

// A damaged store or copy never turns a fenced guest into a permitted one:
// every file and directory of both places is removed, emptied, cut, extended,
// changed in single bytes and replaced by a link, one at a time.
func TestNoDamageToTheRecordsPermitsAFencedGuest(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.stop(identity(0), 1)
	w.refused("undamaged", "hfs-test0", Identity{}, fencebroker.ErrInhibited)
	var paths []string
	for _, root := range []string{w.store, w.copy} {
		if err := filepath.WalkDir(root, func(p string, _ fs.DirEntry, err error) error {
			if p != root {
				paths = append(paths, p)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	tried := 0
	try := func(what string) {
		t.Helper()
		tried++
		for _, id := range []Identity{{}, identity(0)} {
			if _, err := w.launch("hfs-test0", id); err == nil || len(w.host.starts) != 0 {
				t.Fatalf("%s: started %q, %v", what, w.host.starts, err)
			}
		}
	}
	for _, p := range paths {
		aside := filepath.Join(w.dir, "aside")
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		must(os.Rename(p, aside))
		try(p + " removed")
		must(os.Symlink(aside, p))
		try(p + " is a link")
		must(os.Remove(p))
		must(os.Rename(aside, p))
		b, err := os.ReadFile(p)
		if err != nil || len(b) == 0 {
			continue // a directory, or the empty lock
		}
		change := func(what string, c []byte) {
			t.Helper()
			must(os.WriteFile(p, c, 0o600))
			try(p + " " + what)
		}
		change("empty", nil)
		change("cut", b[:len(b)/2])
		change("longer", append(append([]byte{}, b...), 0))
		for i := 0; i < len(b); i += 1 + len(b)/4 {
			c := append([]byte{}, b...)
			c[i] ^= 1
			change("changed", c)
		}
		must(os.WriteFile(p, b, 0o600))
	}
	if tried < 50 {
		t.Fatalf("only %d damages", tried)
	}
	w.refused("repaired", "hfs-test0", Identity{}, fencebroker.ErrInhibited)
}

// raceHost is one guard's view of a guest that goes down as soon as it was
// seen, and checks what holds at the moment of the start.
type raceHost struct {
	t        *testing.T
	w        *world
	granted  bool
	starting *atomic.Int32
	broker   *atomic.Bool
	starts   *atomic.Int32
	up       bool
}

func (h *raceHost) Look(name string) (Facts, error) {
	if h.up {
		return Facts{PID: "4242"}, nil
	}
	return h.w.host.facts[name], nil
}

func (h *raceHost) Start(string) (bool, error) {
	if h.starting.Add(1) != 1 {
		h.t.Error("two launches at the same time")
	}
	if _, err := os.Stat(filepath.Join(h.w.store, tombstone)); err == nil && !h.granted {
		h.t.Error("a fenced guest was started without a grant")
	}
	time.Sleep(200 * time.Microsecond)
	if h.broker.Load() {
		h.t.Error("a broker runs beside the launch")
	}
	h.starts.Add(1)
	h.starting.Add(-1)
	h.up = true
	return true, nil
}

// Guards and a broker that fences run at the same moment over the real locks.
// Whoever is first, no guest starts beside the broker or after its fence.
func TestLaunchesRaceAFence(t *testing.T) {
	t.Parallel()
	var starts, refusals atomic.Int32
	// Eight rounds; on a busy machine more, until both have been seen.
	for round := 0; round < 8 || round < 80 && (starts.Load() == 0 || refusals.Load() == 0); round++ {
		w := newWorld(t)
		var starting atomic.Int32
		var inBroker atomic.Bool
		var all sync.WaitGroup
		for i := range 6 {
			all.Go(func() {
				g := w.guard()
				g.Say, g.sleep = func(string, ...any) {}, time.Sleep
				for range 4 {
					g.Host = &raceHost{t: t, w: w, starting: &starting, broker: &inBroker, starts: &starts}
					if _, err := g.Launch(t.Context(), "hfs-test0", Identity{}); err != nil {
						refusals.Add(1)
						if !errors.Is(err, ErrBusy) && !errors.Is(err, filestore.ErrLocked) && !errors.Is(err, fencebroker.ErrInhibited) {
							t.Errorf("guard %d: %v", i, err)
						}
					}
				}
			})
		}
		all.Go(func() {
			for {
				s, err := filestore.OpenCopiedUnprivileged(w.store, w.copy)
				if errors.Is(err, filestore.ErrLocked) {
					time.Sleep(100 * time.Microsecond)
					continue
				}
				if err != nil {
					t.Error(err)
					return
				}
				inBroker.Store(true)
				if starting.Load() != 0 {
					t.Error("the broker was let in during a launch")
				}
				time.Sleep(time.Millisecond)
				inBroker.Store(false)
				if err := s.Close(); err != nil {
					t.Error(err)
				}
				return
			}
		})
		all.Wait()
		w.stop(identity(0), 1)
		w.refused("after the fence", "hfs-test0", Identity{}, fencebroker.ErrInhibited)
	}
	if starts.Load() == 0 || refusals.Load() == 0 {
		t.Errorf("no race: %d starts, %d refusals", starts.Load(), refusals.Load())
	}
	t.Logf("%d starts, %d refusals", starts.Load(), refusals.Load())
}

// A grant belongs to one launch of one guest: no other identity, half of it,
// another guest's name or an older grant starts anything.
func TestAGrantStartsNothingElse(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.stop(identity(0), 1)
	w.grant(identity(1))
	half := Identity{Incarnation: identity(1).Incarnation, Launch: identity(2).Launch}
	other := Identity{Incarnation: identity(2).Incarnation, Launch: identity(1).Launch}
	for what, id := range map[string]Identity{"fresh": {}, "the fenced one": identity(0), "launch differs": half, "incarnation differs": other,
		"swapped": {Incarnation: identity(1).Launch, Launch: identity(1).Incarnation}} {
		w.refused(what, "hfs-test0", id, fencebroker.ErrInhibited)
	}
	// The host shows hfs-test2 as a fine, stopped guest; only the allowlist lacks it.
	w.host.facts["hfs-test2"] = Facts{Target: w.host.facts["hfs-test1"].Target, Stopped: true, Closed: true}
	for _, name := range []string{"hfs-test2", "rocky", "freebsd", "hfs-test0 ", "HFS-TEST0", "hfs-test0/../rocky", "-f", ""} {
		w.refused("name "+name, name, identity(1), ErrTarget)
	}
	w.stop(identity(1), 2)
	w.refused("a used-up grant", "hfs-test0", identity(1), fencebroker.ErrInhibited)
	w.grant(identity(2))
	w.refused("the older grant", "hfs-test0", identity(1), fencebroker.ErrInhibited)
	if _, err := w.launch("hfs-test0", identity(2)); err != nil {
		t.Error(err)
	}
}

// N1 of REVIEW-mb5-1.md. A full copy of store and tombstone copy from before a
// fence agrees with itself and has locks of its own. A real guard refuses it, and
// every other place, before it takes a lock.
func TestAnOldCopyOfTheStoreIsRefused(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	old := t.TempDir()
	for _, d := range []string{"store", "copy"} {
		if err := os.CopyFS(filepath.Join(old, d), os.DirFS(filepath.Join(w.dir, d))); err != nil {
			t.Fatal(err)
		}
		if err := filepath.WalkDir(filepath.Join(old, d), func(p string, e fs.DirEntry, err error) error {
			if err == nil && e.IsDir() {
				return os.Chmod(p, 0o700) //nolint:gosec // a directory
			}
			return errors.Join(err, os.Chmod(p, 0o600))
		}); err != nil {
			t.Fatal(err)
		}
	}
	w.stop(identity(0), 1)
	w.refused("the real store", "hfs-test0", Identity{}, fencebroker.ErrInhibited)
	broker, err := filestore.OpenCopiedUnprivileged(w.store, w.copy)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = broker.Close() }()
	old1, old2 := filepath.Join(old, "store"), filepath.Join(old, "copy")
	g := Guard{Host: w.host, Say: w.guard().Say}
	for _, places := range [][2]string{{old1, old2}, {InstalledStore, old2}, {old1, InstalledCopy}, {InstalledStore, InstalledStore},
		{InstalledCopy, InstalledStore}, {InstalledStore + "/", InstalledCopy}, {InstalledStore + "/../homelabfs-fence", InstalledCopy}, {}} {
		g.Store, g.Copy = places[0], places[1]
		if _, err := g.Launch(t.Context(), "hfs-test0", Identity{}); !errors.Is(err, ErrPlace) {
			t.Errorf("%q: %v", places, err)
		}
	}
	if len(w.host.starts) != 0 {
		t.Errorf("started %q", w.host.starts)
	}
}
