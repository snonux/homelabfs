package launchguard

// What the record of a start says of the launch before it (docs/spec/Takeover/04-rc14-rc15-rc04-accept-loss.md, "A later start of the guest").

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
)

func launchOf(id Identity) codec.NodeLaunch {
	return codec.NodeLaunch{Node: uid(0x20), Incarnation: id.Incarnation, Launch: id.Launch}
}

// endedBefore asks whether launch id is over by a later start. The inventory looked at the guest in seen, which runs.
func (w *world) endedBefore(id, seen Identity) (codec.Succession, error) {
	w.t.Helper()
	s, err := w.over(w.kernel, standing{w: w, runs: true}, looked{launch: launchOf(seen)}, codec.StopQuestion{Target: codec.Target{VM: uid(0x10), Launch: launchOf(id)}, LaterStart: true})
	return s.Succession, err
}

// dies starts a guard that is gone at f.
func (w *world) dies(id Identity, f *func()) {
	*f = runtime.Goexit // the kernel lets go of the locks
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = w.launch("hfs-test0", id)
	}()
	<-done
	*f = nil
	w.host.starts = nil
}

func (w *world) starts(id Identity) {
	w.t.Helper()
	w.host.starts, w.host.looks = nil, 0
	if _, err := w.launch("hfs-test0", id); err != nil {
		w.t.Fatal(err)
	}
	w.host.starts = nil // it ends by itself, and nobody sees it
}

// The record of a start ends the launch before it. So the guard writes none unless it saw that nothing of that one is there: no guest, no process that
// can become one, no context of the kernel, no way for others to start it, and no word that it could not look.
func TestNoRecordWhileTheLaunchBeforeCanBeThere(t *testing.T) {
	w := newWorld(t)
	first, second := identity(1), identity(2)
	w.starts(first)
	down := w.host.facts["hfs-test0"]
	for what, change := range map[string]func(*Facts){
		"it runs":            func(f *Facts) { f.Stopped, f.PID = false, "42" },
		"not down":           func(f *Facts) { f.Stopped = false },
		"a bhyve":            func(f *Facts) { f.PID = "42" },
		"a start under way":  func(f *Facts) { f.Others = []string{"42"} },
		"a context":          func(f *Facts) { f.Context = true },
		"open to others":     func(f *Facts) { f.Closed = false },
		"another guest":      func(f *Facts) { f.Target.VM = uid(0x11) },
		"the look fails":     func(*Facts) { w.host.lookErr = errors.New("no word") },
		"the permit is kept": func(*Facts) { w.onDisk = errors.New("on the disk") },
	} {
		f := down
		change(&f)
		w.host.facts["hfs-test0"] = f
		if _, err := w.launch("hfs-test0", second); err == nil || len(w.host.starts) != 0 {
			t.Errorf("%s: started: %v", what, err)
		}
		w.host.lookErr, w.onDisk, w.host.facts["hfs-test0"] = nil, nil, down
		if all, err := os.ReadDir(filepath.Join(w.store, "audit")); err != nil || len(all) != 1 {
			t.Fatalf("%s: %d records, %v", what, len(all), err)
		}
		if _, err := w.endedBefore(first, first); !errors.Is(err, fencebroker.ErrNotFound) {
			t.Fatalf("%s: %v", what, err)
		}
	}
	w.starts(first) // the refusals cost it nothing
	w.starts(second)
	if s, err := w.endedBefore(first, second); err != nil || s.Next != 3 || s.By != launchOf(second) {
		t.Fatalf("%+v, %v", s, err)
	}
	w.refused("behind its proof", "hfs-test0", first, fencebroker.ErrInhibited)
}

// The guard dies between the record and the start, or behind the permit. Whether the guest came up or not, the launch before is over, and the one
// that was recorded is not, until the next guard has looked and recorded again. While the permit lies there nobody is told anything.
func TestAGuardThatDiesBehindTheRecord(t *testing.T) {
	first, second, third := identity(1), identity(2), identity(3)
	for what, permit := range map[string]bool{"before the permit": false, "behind it": true} {
		w := newWorld(t)
		w.starts(first)
		if permit {
			w.dies(second, &w.host.onStart)
		} else {
			w.dies(second, &w.onPermitted)
		}
		w.wantPermit("hfs-test0", permit, what)
		s, err := w.endedBefore(first, second)
		if permit != (errors.Is(err, fencebroker.ErrStanding) && strings.Contains(err.Error(), "permit")) || !permit && (err != nil || s.By != launchOf(second)) {
			t.Errorf("%s: %+v, %v", what, s, err)
		}
		if _, err := w.endedBefore(second, second); !errors.Is(err, fencebroker.ErrNotFound) {
			t.Errorf("%s, the one that was recorded: %v", what, err)
		}
		w.starts(third)
		for _, id := range []Identity{first, second} {
			if _, err := w.endedBefore(id, third); err != nil {
				t.Errorf("%s, behind the next guard: %v", what, err)
			}
			w.refused(what, "hfs-test0", id, fencebroker.ErrInhibited)
		}
	}
}

// The guard takes a launch a second time, also under a standing grant, as a start that failed is made again so. It says that this proves nothing about the
// run before, and it says it of no other start.
func TestTheGuardSaysThatALaunchRanBefore(t *testing.T) {
	const text = "was started before (audit 1), and nothing proves"
	w := newWorld(t)
	said := func() bool {
		defer func() { w.said = nil }()
		return strings.Contains(strings.Join(w.said, "\n"), text)
	}
	first, second := identity(1), identity(2)
	if w.starts(first); said() {
		t.Error("the first start")
	}
	if w.starts(first); !said() {
		t.Error("not said")
	}
	if _, err := w.endedBefore(first, first); !errors.Is(err, fencebroker.ErrNotFound) {
		t.Error("the run before is proven over:", err)
	}
	if w.starts(second); said() {
		t.Error("another launch")
	}
	if w.starts(Identity{}); said() {
		t.Error("a launch that was drawn")
	}
	w.refused("over", "hfs-test0", first, fencebroker.ErrInhibited)
	if said() {
		t.Error("a refusal")
	}
}
