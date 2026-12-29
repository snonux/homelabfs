package normalnode

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Second look of the independent review of 4d-6, second step: the cures themselves.

// cutListing ends the first cuts listings of dir after one name, with err.
type cutListing struct {
	*vfs.Simulator
	dir   string
	cuts  int
	err   error
	lists int
	ends  context.CancelFunc // called at the first cut, or nil
}

type cutDir struct {
	vfs.Dir
	of *cutListing
}

func (d *cutListing) OpenDir(ctx context.Context, name string) (vfs.Dir, error) {
	dir, err := d.Simulator.OpenDir(ctx, name)
	if err != nil || name != d.dir {
		return dir, err
	}
	if d.lists++; d.lists > d.cuts {
		return dir, nil
	}
	return cutDir{dir, d}, nil
}

func (d cutDir) ReadDir(ctx context.Context, _ int) ([]vfs.Entry, error) {
	out, _ := d.Dir.ReadDir(ctx, 1)
	if d.of.ends != nil {
		d.of.ends()
	}
	return out, d.of.err
}

// F2: a listing that is cut a few times is read whole at last, one that is always cut, or cut
// by the disk, is a refusal that is looked at again; a stop in between is only a stop.
func TestReview4d6b2AListingThatIsCut(t *testing.T) {
	c, ofA, _ := written(t, 481)
	dir := filepath.Dir(lookFrames4d6(ofA)[0])
	for _, test := range []struct {
		cuts, lists int
		err         error
		stop, pass  bool
	}{
		{4, 5, os.ErrNotExist, false, true}, {100, 5, os.ErrNotExist, false, false}, {1, 1, errInjected, false, false}, {100, 1, os.ErrNotExist, true, false},
	} {
		for _, whole := range []bool{true, false} {
			disk := &cutListing{Simulator: diskWith(t, ofA), dir: dir, cuts: test.cuts, err: test.err}
			ctx, cancel := context.WithCancel(t.Context())
			if test.stop {
				disk.ends = cancel
			}
			n := wholeNode(t, c, disk, c.authority)
			n.phaseLook = whole
			err := n.lookForEarlierData(ctx, c.authority)
			cancel()
			t.Logf("%+v whole %v: %d lists, %v", test, whole, disk.lists, err)
			switch {
			case test.stop:
				if !errors.Is(err, context.Canceled) || errors.Is(err, ErrEarlierData) || n.earlier.err != nil || disk.lists > 2 {
					t.Errorf("a stop: %d lists, %v, kept %v", disk.lists, err, n.earlier.err)
				}
			case whole && test.pass != (err == nil), whole && disk.lists != test.lists:
				t.Errorf("%+v: %d lists, %v", test, disk.lists, err)
			case whole && !test.pass && (n.earlier.left == 0 || !errors.Is(err, ErrEarlierData)):
				t.Errorf("%+v: not looked at again: %v", test, err)
			}
		}
	}
}

// F3: a first install that fails is no installed authority: the next try reads the disk
// again, and what follows it is short again; after a real one no pass is ever kept.
func TestReview4d6b2PassesAroundAFailedFirstInstall(t *testing.T) {
	c, ofA, _ := written(t, 482)
	frames := len(lookFrames4d6(ofA))
	disk := &counting{Backend: diskWith(t, ofA)}
	n := wholeNode(t, c, disk, c.authority)
	look := func() int {
		t.Helper()
		disk.opens = 0
		if err := n.lookForEarlierData(t.Context(), c.authority); err != nil {
			t.Fatal(err)
		}
		return disk.opens
	}
	if a, b := look(), look(); a != frames || b >= frames {
		t.Fatal(a, b)
	}
	n.repl.source = ReadSourceFunc(nil)
	n.repl.mu.Lock()
	n.repl.generation++ // as an install that fails leaves it
	n.repl.mu.Unlock()
	n.repl.source = nil
	if a, b := look(), look(); a != frames || b >= frames {
		t.Fatal(a, b)
	}
	if ok, err := n.InstallAuthority(); !ok || err != nil {
		t.Fatal(err)
	}
	if a, b := look(), look(); a != frames || b != frames {
		t.Fatal(a, b)
	}
}

// F1: one reservation gives every volume of a closure the same epoch (coord.buildAttempt),
// and the transition demands that (checkSuccessor). So a successor whose volumes are in
// different epochs is none that the coordination service gave out.
func TestReview4d6b2TheEpochsOfOneReservation(t *testing.T) {
	old := testAuthority(t)
	two := old.Volumes[0]
	two.Volume, two.Epoch = id(14), old.Volumes[0].Epoch+4
	old.Volumes = append(slices.Clone(old.Volumes), two)
	next := old
	next.ManifestVersion++
	next.OwnerPartner.Incarnation = id(77)
	try := func(x, y uint64) error {
		next.Volumes = slices.Clone(old.Volumes)
		next.Volumes[0].Epoch, next.Volumes[1].Epoch = x, y
		if _, err := record.EncodeNormalAuthority(next); err != nil {
			t.Fatal(err)
		}
		return successorWithAnotherB(old, next)
	}
	low, high := old.Volumes[0].Epoch, two.Epoch
	if err := try(high+1, high+1); err != nil {
		t.Fatalf("what a reservation gives: %v", err)
	}
	if try(high+2, high+2) == nil || try(high+1, high) == nil {
		t.Fatal("too far, or not later")
	}
	if try(low+1, high+1) == nil {
		t.Errorf("volumes in epochs %d and %d, which no one reservation gives, are taken", low+1, high+1)
	}
}

// F4 at the start: what a stop while the startup floor asks makes of Start.
func TestReview4d6b2AStopWhileTheFloorOfTheStartAsks(t *testing.T) {
	h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	h.cfg.Replication.Promises.Grants = &stoppingGrants{stop: cancel}
	n, err := Start(ctx, h.cfg)
	t.Logf("started %v: %v", n != nil, err)
	if err == nil {
		_ = n.Close()
	} else if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	h.cfg.Replication.Promises.Grants = h.grants
	if n := h.start(); !n.repl.Installed() { // the lock and everything else was given back
		t.Fatal("the next start installs nothing")
	}
}
