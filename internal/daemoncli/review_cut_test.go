//go:build linux

package daemoncli

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/oldspace"
	"git.buetow.org/homelabfs/internal/vfs"
	"git.buetow.org/homelabfs/internal/workstats"
)

// Review of 6m5: the time ends a removal at each change that it makes, before it and right after it.

// cutter ends the time of the removal at its n-th change.
type cutter struct {
	n     int
	after bool
	over  context.CancelFunc
	did   string // the change at which the time ended
}

func (c *cutter) change(ctx context.Context, what string, do func(context.Context) error) error {
	c.n--
	if c.n != 0 {
		return do(ctx)
	}
	c.did = what
	if !c.after {
		c.over()
		return do(ctx)
	}
	err := do(ctx)
	c.over()
	return err
}

// use puts it between the daemon and its disk.
func (c *cutter) use(t *testing.T) {
	t.Cleanup(func() {
		oldSpaceFS = func(f oldspace.FS) oldspace.FS { return f }
		roomLimit = context.WithDeadline
	})
	oldSpaceFS = func(f oldspace.FS) oldspace.FS { return cutDisk{f, c} }
	roomLimit = func(ctx context.Context, _ time.Time) (context.Context, context.CancelFunc) {
		limited, cancel := context.WithCancel(ctx)
		c.over = cancel
		return limited, cancel
	}
}

type cutPlace struct {
	vfs.Place
	c *cutter
}

func (p cutPlace) Enter(ctx context.Context, name string) (vfs.Place, error) {
	in, err := p.Place.Enter(ctx, name)
	if err != nil {
		return nil, err
	}
	return cutPlace{in, p.c}, nil
}

func (p cutPlace) Rename(ctx context.Context, from, to string) error {
	return p.c.change(ctx, "rename to "+to, func(ctx context.Context) error { return p.Place.Rename(ctx, from, to) })
}

func (p cutPlace) Unlink(ctx context.Context, name string) error {
	return p.c.change(ctx, "unlink "+name, func(ctx context.Context) error { return p.Place.Unlink(ctx, name) })
}

func (p cutPlace) Rmdir(ctx context.Context, name string) error {
	return p.c.change(ctx, "rmdir "+name, func(ctx context.Context) error { return p.Place.Rmdir(ctx, name) })
}

func (p cutPlace) Sync(ctx context.Context) error {
	return p.c.change(ctx, "sync", p.Place.Sync)
}

type cutDisk struct {
	oldspace.FS
	c *cutter
}

func (f cutDisk) Place(ctx context.Context) (vfs.Place, error) {
	p, err := f.FS.Place(ctx)
	if err != nil {
		return nil, err
	}
	return cutPlace{p, f.c}, nil
}

// cutState is what the disk says of a workspace: whole, begun (the next start goes on), bare (it has
// lost its marker, so no start goes on with it) or gone.
func cutState(t *testing.T, c Config, id string) string {
	t.Helper()
	switch {
	case !present(filepath.Join(workspacesDir(c), id)):
		return "gone"
	case markerOf(t, c, id) == "":
		return "bare"
	case markerOf(t, c, id) == oldspace.Removing || !present(filepath.Join(workspacesDir(c), id, "progress")):
		return "begun"
	}
	return "whole"
}

func TestReviewTheSentenceOfACutAgainstTheDisk(t *testing.T) {
	c := removingVolume(t)
	older := killedDaemon(t, c)
	killedDaemon(t, c)
	aside := filepath.Join(t.TempDir(), "older")
	copyDir := func(from, to string) {
		t.Helper()
		if out, err := exec.Command("cp", "-a", from, to).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	dir := filepath.Join(workspacesDir(c), older)
	copyDir(dir, aside)
	noRoomFor(t, 1<<30, freedWait)
	cut := &cutter{}
	cut.use(t)
	seen := map[string]int{}
	for _, after := range []bool{false, true} {
		for n := 1; ; n++ {
			if err := os.RemoveAll(dir); err != nil {
				t.Fatal(err)
			}
			copyDir(aside, dir)
			cut.n, cut.after, cut.did = n, after, ""
			leapingClock(t)
			_, err := openLocalWith(t.Context(), c, nfsDefault)
			if !errors.Is(err, errStartRoom) {
				t.Fatal(err)
			}
			if cut.did == "" {
				break
			}
			says, state := strings.Contains(err.Error(), "The time ended a removal"), cutState(t, c, older)
			seen[state]++
			// After its last step the removal had ended, and it counts as one.
			done := state == "gone" && strings.Contains(err.Error(), "With remove_old_workspaces 1 workspaces")
			switch {
			case says == (state == "whole" || done):
				t.Errorf("cut at change %d (%s, after it: %v): the disk says %s, the sentence is there: %v", n, cut.did, after, state, says)
			case says && !strings.Contains(err.Error(), saysCut): // it promises only what has its marker (F2)
				t.Errorf("cut at change %d (%s, after it: %v), the disk says %s: %v", n, cut.did, after, state, err)
			}
		}
	}
	t.Log(seen)
	if seen["whole"] == 0 || seen["begun"] < 10 || seen["bare"] == 0 || seen["gone"] == 0 {
		t.Error("the cuts did not meet every state")
	}
}

// lateCancel is a context that somebody cancels at the n-th question for its error.
type lateCancel struct {
	context.Context
	cancel context.CancelFunc
	left   atomic.Int64
}

func (c *lateCancel) Err() error {
	if c.left.Add(-1) == 0 {
		c.cancel()
	}
	return c.Context.Err()
}

// A start that is told to stop in the middle of the reading that a removal needs removes nothing.
func TestReviewNoRemovalBeforeTheReadingEnds(t *testing.T) {
	c := removingVolume(t)
	l := swept(t, c)
	putTailFiles(t, l, 0, 12)
	closeTrimVolume(t, l)
	old := []string{currentOf(l), killedStart(t, c)}
	noRoomFor(t, 1<<30, freedWait)
	inside, size := 0, journalSize(t, c)
	for n := int64(1); ; n += 1 + n/8 {
		leapingClock(t)
		plain, cancel := context.WithCancel(t.Context())
		ctx := &lateCancel{Context: plain, cancel: cancel}
		ctx.left.Store(n)
		before := workstats.Read()
		_, err := openLocalWith(ctx, c, nfsDefault)
		read := workstats.Read().Sub(before).RecordBytesRead
		cancel()
		if err == nil {
			t.Fatal("it started without room")
		}
		have := workspacesOf(t, c)
		if read < size {
			if read > 0 {
				inside++
			}
			for _, id := range old {
				if !slices.Contains(have, id) {
					t.Fatalf("%d of %d bytes were read, and %s is gone: %v", read, size, id, err)
				}
			}
		}
		if ctx.left.Load() > 0 {
			break // the start ended before the n-th question
		}
	}
	if inside < 3 {
		t.Fatalf("only %d stops were inside the reading", inside)
	}
	if have := workspacesOf(t, c); slices.Contains(have, old[1]) && slices.Contains(have, old[0]) {
		t.Fatal("the last start, which read all, removed nothing: this shows nothing")
	}
}
