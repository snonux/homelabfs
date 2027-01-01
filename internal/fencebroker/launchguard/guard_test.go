package launchguard

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/fencebroker/filestore"
	"git.buetow.org/homelabfs/internal/fencebroker/handin"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// A VM that was never fenced starts as a fresh launch. Every look and the
// start happen under both locks (fakeHost checks), and both are free again.
func TestLaunchOfAVMThatWasNeverFenced(t *testing.T) {
	w := newWorld(t)
	a, err := w.launch("hfs-test0", Identity{})
	if err != nil || a.PID != "4242" || a.Launch.Node != uid(0x20) || !a.Launch.Launch.Valid() || !a.Launch.Incarnation.Valid() {
		t.Fatalf("%+v %v", a, err)
	}
	b, err := w.launch("hfs-test1", Identity{})
	if err != nil || b.Launch.Node != uid(0x21) || b.Launch.Launch == a.Launch.Launch || b.Launch.Incarnation == a.Launch.Incarnation {
		t.Fatalf("%+v %v", b, err)
	}
	if got := strings.Join(w.host.starts, " "); got != "hfs-test0 hfs-test1" {
		t.Errorf("starts: %s", got)
	}
	w.wantLocks(false, "after the launches")
}

func TestRefusalsStartNothing(t *testing.T) {
	facts := func(change func(*Facts)) func(*world) {
		return func(w *world) { f := w.host.facts["hfs-test0"]; change(&f); w.host.facts["hfs-test0"] = f }
	}
	remove := func(name string) func(*world) {
		return func(w *world) {
			if err := os.Remove(filepath.Join(w.dir, name)); err != nil {
				w.t.Fatal(err)
			}
		}
	}
	for name, c := range map[string]struct {
		change func(*world)
		kind   error
	}{
		"other UUID":           {facts(func(f *Facts) { f.Target.VM = uid(0x11) }), ErrHost},
		"other configuration":  {facts(func(f *Facts) { f.Target.ConfigSHA256 = hashOf(9) }), ErrHost},
		"other dataset":        {facts(func(f *Facts) { f.Target.Datasets = []uint64{7} }), ErrHost},
		"other disk":           {facts(func(f *Facts) { f.Target.Disks = []record.Hash{hashOf(9)} }), ErrHost},
		"already running":      {facts(func(f *Facts) { f.Stopped, f.PID = false, "17" }), ErrHost},
		"neither up nor down":  {facts(func(f *Facts) { f.Stopped = false }), ErrHost},
		"a late start":         {facts(func(f *Facts) { f.Others = []string{"5000"} }), ErrHost},
		"a vmm context":        {facts(func(f *Facts) { f.Context = true }), ErrHost},
		"others can start it":  {facts(func(f *Facts) { f.Closed = false }), ErrHost},
		"no answer":            {func(w *world) { w.host.lookErr = os.ErrDeadlineExceeded }, ErrHost},
		"no helper lock":       {remove("store/lock"), ErrBusy},
		"writable helper lock": {func(w *world) { must(w.t, os.Chmod(filepath.Join(w.store, "lock"), 0o666)) }, ErrBusy},
		"symlinked helper lock": {func(w *world) {
			remove("store/lock")(w)
			w.write("elsewhere", nil)
			must(w.t, os.Symlink("../elsewhere", filepath.Join(w.store, "lock")))
		}, ErrBusy},
		"no allowlist":   {remove("store/allowlist.bin"), fencebroker.ErrConfig},
		"empty copy":     {remove("copy/allowlist.bin"), fencebroker.ErrConfig},
		"no copy at all": {func(w *world) { must(w.t, os.RemoveAll(w.copy)) }, unix.ENOENT},
		"corrupt tombstone": {func(w *world) {
			w.write("store/"+tombstone, []byte("x"))
			w.write("copy/"+tombstone, []byte("x"))
		}, fencebroker.ErrCorrupt},
		"tombstone only in the copy": {func(w *world) { w.write("copy/"+tombstone, []byte("x")) }, fencebroker.ErrIncident},
	} {
		w := newWorld(t)
		c.change(w)
		w.refused(name, "hfs-test0", Identity{}, c.kind)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// Names outside the allowlist: the first group never reaches a lock.
func TestOnlyEnrolledGuests(t *testing.T) {
	w := newWorld(t)
	for _, name := range []string{"", "rocky", "freebsd", "hfs-test3", "HFS-TEST0", "hfs-test0 ", "-f"} {
		w.refused(name, name, Identity{}, ErrTarget)
	}
	w.host.facts["hfs-test2"] = w.host.facts["hfs-test1"]
	w.refused("known but not enrolled", "hfs-test2", Identity{}, ErrTarget)
	w.wantLocks(false, "after the refusals")

	// An allowlist with the guest of a fourth node is of no cluster on this host: it starts none of its guests.
	a := allowlist()
	a.Targets[1].Name = "hfs-test3"
	raw, err := codec.EncodeAllowlist(a)
	must(t, err)
	w.write("store/allowlist.bin", raw)
	w.write("copy/allowlist.bin", raw)
	w.refused("beside a guest that this host has not", "hfs-test0", Identity{}, ErrTarget)
}

// A broker holds its locks as long as it runs: no launch then. What it wrote
// until the very moment the exclusion is taken counts, so a read from before
// the exclusion would be noticed here.
func TestTheBrokerCannotWriteBetweenReadAndLaunch(t *testing.T) {
	w := newWorld(t)
	w.broker(func(*fencebroker.Broker) {
		lock, err := lockHelper(filepath.Join(w.store, "lock"), os.Getuid(), nil)
		must(t, err) // the broker itself does not hold the helper's lock
		must(t, lock.Close())
		w.refused("beside a broker", "hfs-test0", Identity{}, filestore.ErrLocked)
	})
	w.onExclude = func() { w.onExclude = nil; w.stop(identity(0), 1) }
	w.refused("fenced at the last moment", "hfs-test0", Identity{}, fencebroker.ErrInhibited)
	if _, err := w.launch("hfs-test1", Identity{}); err != nil {
		t.Errorf("the other VM: %v", err)
	}
}

// After a fence only the granted recovery launch starts, named explicitly.
func TestFencedVMStartsOnlyItsRecoveryLaunch(t *testing.T) {
	w := newWorld(t)
	w.stop(identity(0), 1)
	w.refused("revoked", "hfs-test0", identity(0), fencebroker.ErrInhibited)
	w.refused("fresh", "hfs-test0", Identity{}, fencebroker.ErrInhibited)
	w.grant(identity(1))
	w.refused("fresh beside a grant", "hfs-test0", Identity{}, fencebroker.ErrInhibited)
	w.refused("half of the grant", "hfs-test0", Identity{Incarnation: identity(1).Incarnation, Launch: identity(2).Launch}, fencebroker.ErrInhibited)
	w.refused("half an identity", "hfs-test0", Identity{Launch: identity(1).Launch}, fencebroker.ErrTarget)
	if s, err := w.launch("hfs-test0", identity(1)); err != nil || s.Launch != (codec.NodeLaunch{Node: uid(0x20), Incarnation: identity(1).Incarnation, Launch: identity(1).Launch}) {
		t.Fatalf("granted: %+v %v", s, err)
	}
}

// R2 of the second lb5 review over the real files: a grant that was replaced
// stays refused when only the tombstone is put back, in one place or in both.
func TestReplacedGrantIsRefusedAfterARollback(t *testing.T) {
	w := newWorld(t)
	w.stop(identity(0), 1)
	w.grant(identity(1))
	old := w.read("store/" + tombstone)
	w.grant(identity(2))
	w.write("store/"+tombstone, old)
	w.refused("store put back", "hfs-test0", identity(1), fencebroker.ErrIncident)
	w.write("copy/"+tombstone, old)
	w.refused("both put back", "hfs-test0", identity(1), fencebroker.ErrIncident)
}

// A launch whose bhyve stays invisible keeps both locks for as long as that
// lasts (fakeHost checks at every look), also after a failed command, failed
// looks and a cancelled context. It says so.
func TestLocksStayUntilTheBhyveIsVisible(t *testing.T) {
	w := newWorld(t)
	ctx, cancel := context.WithCancel(t.Context())
	w.host.appearsAfter, w.host.onStart = 2*reportEvery+5, cancel
	w.host.startErr, w.host.afterErr = errors.New("exit status 1"), errors.New("vm list failed")
	s, err := w.guard().Launch(ctx, "hfs-test0", Identity{})
	if err != nil || s.PID != "4242" || w.host.looks != 2*reportEvery+5 || w.slept != w.host.looks-1 {
		t.Fatalf("%+v %v after %d looks, %d pauses", s, err, w.host.looks, w.slept)
	}
	said := strings.Join(w.said, "\n")
	if strings.Count(said, "both locks stay held") != 2 || !strings.Contains(said, "exit status 1") {
		t.Errorf("said %s", said)
	}
	w.wantLocks(false, "after the launch")
}

func TestBeforeTheStart(t *testing.T) {
	w := newWorld(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := w.guard().Launch(ctx, "hfs-test0", Identity{}); !errors.Is(err, context.Canceled) || len(w.host.starts) != 0 {
		t.Errorf("cancelled: %v, starts %q", err, w.host.starts)
	}
	w.host.notRun = os.ErrNotExist
	if _, err := w.launch("hfs-test0", Identity{}); !errors.Is(err, ErrStart) || !errors.Is(err, os.ErrNotExist) || w.host.looks != 0 {
		t.Errorf("command missing: %v", err)
	}
	w.wantLocks(false, "after both")
	w.wantPermit("hfs-test0", false, "after both")
}

// What bhyve reads at the start names the very launch that was recorded, of the VM and the node of the allowlist.
func TestThePermitTellsTheGuestItsLaunch(t *testing.T) {
	for _, id := range []Identity{{}, identity(1)} {
		w := newWorld(t)
		var permit []byte
		w.host.onStart = func() {
			var err error
			permit, err = os.ReadFile(w.guard().permitPath("hfs-test1"))
			must(t, err)
		}
		s, err := w.launch("hfs-test1", id)
		must(t, err)
		records, err := filestore.ReadUnprivileged(w.store, w.copy)
		must(t, err)
		target, err := enrolled(records, "hfs-test1")
		must(t, err)
		if s.Launch.Node != target.Node || id != (Identity{}) && id != (Identity{s.Launch.Incarnation, s.Launch.Launch}) {
			t.Errorf("started %+v for %+v", s, id)
		}
		if want := handin.Bhyve(codec.Target{VM: target.VM, Launch: s.Launch}); !bytes.Equal(permit, want) {
			t.Errorf("the permit says %q, want %q", permit, want)
		}
	}
}

// A helper call that ends in time only delays the launch; one that does not
// refuses it.
func TestHelperLockIsWaitedFor(t *testing.T) {
	path := filepath.Join(newWorld(t).store, "lock")
	held, err := lockHelper(path, os.Getuid(), nil)
	must(t, err)
	n := 0
	sleep := func(release int) func(time.Duration) {
		return func(time.Duration) {
			if n++; n == release {
				must(t, held.Close())
			}
		}
	}
	if _, err := lockHelper(path, os.Getuid(), sleep(-1)); !errors.Is(err, ErrBusy) || n != lockTries-1 {
		t.Fatalf("held: %v after %d pauses", err, n)
	}
	n = 0
	f, err := lockHelper(path, os.Getuid(), sleep(3))
	if err != nil || n != 3 {
		t.Fatalf("released: %v after %d pauses", err, n)
	}
	must(t, f.Close())
	if _, err := lockHelper(path, os.Getuid()+1, nil); !errors.Is(err, ErrBusy) {
		t.Errorf("foreign owner: %v", err)
	}
}

// A guard that was killed after its start leaves its permit. The next one, also
// one that refuses, removes it, and never the other guest's.
func TestALeftPermitIsTakenAway(t *testing.T) {
	w := newWorld(t)
	w.write("store/permits/permit-hfs-test0", nil)
	w.write("store/permits/permit-hfs-test1", nil)
	w.stop(identity(0), 1)
	w.refused("fenced", "hfs-test0", Identity{}, fencebroker.ErrInhibited)
	w.wantPermit("hfs-test1", true, "the other guest")
	if _, err := w.launch("hfs-test1", Identity{}); err != nil {
		t.Error(err)
	}
	w.wantPermit("hfs-test1", false, "after its launch")
}

// Locks and permit go together: while the permit cannot be removed the guard
// stays, and one that cannot be removed at the beginning refuses.
func TestThePermitGoesBeforeTheLocks(t *testing.T) {
	w := newWorld(t)
	path := w.guard().permitPath("hfs-test0")
	blocked := filepath.Join(path, "x")
	w.host.onStart = func() {
		must(t, os.Remove(path))
		must(t, os.MkdirAll(blocked, 0o700)) // not empty: cannot be removed
	}
	g := w.guard()
	pauses := 0
	g.sleep = func(time.Duration) {
		if pauses++; pauses == 5 {
			must(t, os.Remove(blocked))
		}
		w.wantLocks(true, "with the permit there")
	}
	if s, err := g.Launch(t.Context(), "hfs-test0", Identity{}); err != nil || s.PID != "4242" || pauses != 5 {
		t.Fatalf("%+v %v after %d pauses", s, err, pauses)
	}
	if said := strings.Join(w.said, "\n"); strings.Count(said, "its permit stays") != 1 {
		t.Errorf("said %s", said)
	}
	w.wantLocks(false, "after the launch")
	w.wantPermit("hfs-test0", false, "after the launch")
	must(t, os.MkdirAll(blocked, 0o700))
	starts := len(w.host.starts)
	if _, err := w.launch("hfs-test0", Identity{}); !errors.Is(err, ErrPermit) || len(w.host.starts) != starts {
		t.Errorf("a permit that stays: %v", err)
	}
}

// A child of the guard, as bhyve is, does not keep the locks.
func TestChildrenDoNotInheritTheLocks(t *testing.T) {
	w := newWorld(t)
	var child *exec.Cmd
	w.host.onStart = func() {
		child = exec.Command("sleep", "60")
		must(t, child.Start())
	}
	_, err := w.launch("hfs-test0", Identity{})
	must(t, err)
	w.wantLocks(false, "while the child runs")
	must(t, child.Process.Kill())
	_ = child.Wait()
}
