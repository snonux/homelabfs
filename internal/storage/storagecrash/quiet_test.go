package storagecrash

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/apply"
	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/storage"
)

// When nothing is in flight. The worker answers a command after its last apply, and
// only an apply cuts. So after an answer two things can still change the volume: the
// commit of the last cut, and the trim to the floor that this commit named. Both leave
// a sign that needs no clock: the store passes storage.layer-dropped once for each
// storage.cut, and the trim reports the floor it reached. A pause without a change is
// no sign: one fsync, or a process that gets no CPU, can take longer than any pause.

// quiet waits until no commit and no trim of n changes the volume any more. No command
// may be in flight. n.step counts the commits, from before the start on.
func quiet(n *node) error {
	if err := n.step.until("the commit of the last cut", n.step.idle); err != nil {
		return err
	}
	if !n.v.Trim {
		return nil
	}
	floor := storage.MarkSequence(n.service.Status().Catalog.Floor)
	reached := func() bool { return storage.MarkSequence(n.service.Trim().Anchor) >= floor }
	failed := func() bool { return n.service.Trim().Failures != 0 }
	if err := n.step.until(fmt.Sprintf("the trim to floor %d", floor), func() bool { return reached() || failed() }); err != nil {
		return err
	}
	if !reached() {
		return fmt.Errorf("the trim to floor %d failed: %s", floor, n.service.Trim().Last)
	}
	return nil
}

// attachInStep is attach for a node that runs in step with its committer, as a child in
// lockstep does: each apply waits for the commit before it (stepApplies), each command
// for quiet.
func attachInStep(t *testing.T, v volume) (*node, *failpoint.Control) {
	t.Helper()
	reg, ctl := failpoint.NewForTesting()
	n := attach(t, v, reg)
	stepApplies(t, n, ctl)
	n.settle = func() error { return quiet(n) }
	return n, ctl
}

// stepApplies makes each apply of n wait for the commit before it. Which record exists
// after which command then depends on the script alone. Without it a cut that finds the
// last commit pending falls away, so a slow disk or a busy CPU gives other records.
func stepApplies(t *testing.T, n *node, ctl *failpoint.Control) {
	t.Helper()
	step, err := newLockstep(ctl)
	if err != nil {
		t.Fatal(err)
	}
	n.step = step
	hook := n.c.Apply.Hook
	n.c.Apply.Hook = func(ctx context.Context, b apply.Boundary) error {
		if b == apply.BeforeApply {
			if err := step.until("a commit before an apply", step.idle); err != nil {
				t.Error(err) // the command's reply has only a code
				return err
			}
		}
		return hook(ctx, b)
	}
}

// slowed makes every commit and every removal of a segment take d longer, as a disk with
// a slow fsync does.
func slowed(t *testing.T, ctl *failpoint.Control, d time.Duration) {
	t.Helper()
	for _, at := range []failpoint.Name{failpoint.StorageCommitFlushed, failpoint.StorageCommitPages, failpoint.StorageTrimBeforeUnlink, failpoint.StorageTrimUnlinked} {
		if _, err := ctl.Enable(at, failpoint.Rule{Action: failpoint.Sleep, Duration: d}); err != nil {
			t.Fatal(err)
		}
	}
}

// TestGrowOnSlowDisk: grow finds the same moments on a slow disk as on a fast one, and
// each copy is one of a volume at rest: its index holds the record that the service
// reported, and its journal starts right after that record's floor.
func TestGrowOnSlowDisk(t *testing.T) {
	const ops = 30 // the first trim is within them
	var runs [2][]moment
	for i, d := range []time.Duration{0, 15 * time.Millisecond} {
		v := format(t, t.TempDir())
		v.Reuse, v.Trim = true, true
		runs[i] = growSlowed(t, "a", v, 8, ops, map[string][]byte{}, d)
		for _, m := range runs[i] {
			epoch, floor, next := keptMarks(t, m.v)
			first := firstOf(t, journalFiles(t, m.v)[0])
			if epoch != m.epoch || floor != m.floor || next != m.next || first != m.floor+1 {
				t.Errorf("slowed by %v, %s: the copy has record %d, floor %d, next_floor %d and a journal from %d; reported %d, %d, %d",
					d, m.name, epoch, floor, next, first, m.epoch, m.floor, m.next)
			}
		}
	}
	marks := func(ms []moment) (out []string) {
		for _, m := range ms {
			out = append(out, fmt.Sprintf("%s: record %d floor %d next_floor %d through %d", m.name, m.epoch, m.floor, m.next, m.through))
		}
		return out
	}
	fast, slow := marks(runs[0]), marks(runs[1])
	if len(fast) == 0 || runs[0][len(fast)-1].floor == 0 {
		t.Fatalf("fixture: no trim: %q", fast)
	}
	if fmt.Sprint(fast) != fmt.Sprint(slow) {
		t.Errorf("a slow disk gives other moments:\nfast %q\nslow %q", fast, slow)
	}
}

// TestQuietSaysWhatItWaitsFor: a commit that does not end is an error that names it, not
// a volume taken for quiet.
func TestQuietSaysWhatItWaitsFor(t *testing.T) {
	v := format(t, t.TempDir())
	v.Reuse, v.Trim = true, true
	reg, ctl := failpoint.NewForTesting()
	n := attach(t, v, reg)
	defer n.close()
	var err error
	if n.step, err = newLockstep(ctl); err != nil {
		t.Fatal(err)
	}
	if err = n.start(0); err != nil {
		t.Fatal(err)
	}
	if err = quiet(n); err != nil {
		t.Fatal(err)
	}
	held, err := ctl.Enable(failpoint.StorageCommitPages, failpoint.Rule{Action: failpoint.Block})
	if err != nil {
		t.Fatal(err)
	}
	done := newDone(func() error { return n.run(op{Kind: "create", Name: "file"}, func(string) {}, func() {}) })
	<-held.Triggered()
	n.step.limit = 50 * time.Millisecond
	err = quiet(n)
	held.Release()
	if want := "the commit of the last cut"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("with a commit held: %v, want an error that names %q", err, want)
	}
	n.step.limit = lockstepWait
	if err = errors.Join(<-done, quiet(n)); err != nil {
		t.Fatal(err)
	}
}
