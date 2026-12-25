package receiver

import (
	"context"
	"errors"
	"io/fs"
	"strings"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

// Sixth review of cl5 (REVIEW-cl5-6.md), place 1: is the directory durable before any frame is
// taken in a doubt or after a loss? The node has copies of two journals, f and g. The daemon
// sees that something is wrong with f. Then g takes a frame. Spec: "Before a daemon takes a
// frame for a copy after a loss or in a doubt [...] replica-lost-v3 is made and synced".
//
// Q2: the noting of f's loss fails (a full disk). Only f is closed. g takes frames in the same
// launch, and there is no trace. The spec's second way of a loss without a trace says "then no copy
// took a frame in that launch".
// Q1 is a test of the real daemon (daemoncli): a journal of this node does not open.
// Q6: f's copy itself is damaged within, which only a loss does.
func TestRcl6Q2_AnotherCopyTakesFramesWithoutATrace(t *testing.T) {
	for name, wrong := range map[string]func(t *testing.T, c *vfstest.Cut, f *foreign) *Receiver{
		"Q2 the noting failed": func(t *testing.T, c *vfstest.Cut, f *foreign) *Receiver {
			rcl6Lose(t, c, f, 3)
			r, err := starts(t, rcl6Full{c}, 63, 62)
			if err != nil || r.Status(f.stream).State != StateFailed {
				t.Fatalf("%v; f is not closed: %+v", err, r.Status(f.stream))
			}
			return r
		},
		"Q6 a copy is damaged within": func(t *testing.T, c *vfstest.Cut, f *foreign) *Receiver {
			rcl6Lose(t, c, f, 2)
			r, err := starts(t, c, 63, 62)
			if err != nil || r.Status(f.stream).State != StateFailed {
				t.Fatalf("%v %+v", err, r.Status(f.stream))
			}
			return r
		},
	} {
		t.Run(name, func(t *testing.T) {
			c := rcl5eDisk(t)
			r, err := starts(t, c, 62)
			if err != nil {
				t.Fatal(err)
			}
			f, g := newForeign(t, origins[0]), newForeign(t, origins[1])
			for range 3 {
				if _, err := r.Ingest(t.Context(), id(30), f.next()); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := r.Ingest(t.Context(), id(30), g.next()); err != nil {
				t.Fatal(err)
			}
			if err := r.Flush(t.Context()); err != nil {
				t.Fatal(err)
			}
			r = wrong(t, c, f)
			before := namesBelow(t, c, lostRoot)
			// OPEN until step 2 (branch cl5-traces): this test shows the finding and fails once it is cured; turn
			// it round then, to the reviewer's form (an error if g took a frame and there is no trace). The spec
			// names both as losses without a trace (Checkpoints-W3-noted-disks.md, case 2).
			reply, err := r.Ingest(t.Context(), id(30), g.next())
			if err != nil {
				t.Fatalf("cured: g is closed too (%v). Turn this test round", err)
			}
			c.Crash()
			_, err = c.Stat(t.Context(), lostRoot)
			if reply.Action != Appended || err == nil {
				t.Fatalf("cured: g took frame %d only with a trace (%v). Turn this test round", reply.Through, err)
			}
			t.Logf("OPEN: g took frame %d, and there is no trace (below it before: %q)", reply.Through, before)
		})
	}
}

// rcl6Full has no room for the trace.
type rcl6Full struct{ segment.Backend }

func (b rcl6Full) Mkdir(ctx context.Context, name string, mode fs.FileMode) error {
	if strings.HasPrefix(name, lostRoot) {
		return syscall.EDQUOT
	}
	return b.Backend.Mkdir(ctx, name, mode)
}

func rcl6Lose(t *testing.T, c *vfstest.Cut, f *foreign, n int) {
	t.Helper()
	if err := errors.Join(c.Unlink(t.Context(), copyFile(f.stream, n)), c.SyncDir(t.Context(), replicaDirectory(f.stream))); err != nil {
		t.Fatal(err)
	}
}

// Guard: the trace is on the disk after a power cut right behind the first frame that a copy
// takes after its own noted loss, whatever the place of an earlier cut.
func TestRcl6TheTraceIsDurableBeforeTheFrame(t *testing.T) {
	t.Parallel()
	var f *foreign
	places, frames := 0, 0
	vfstest.Sweep(t, func(t *testing.T, c *vfstest.Cut) {
		r, err := starts(t, c, 62)
		if err != nil {
			t.Fatal(err)
		}
		f = newForeign(t, origins[0])
		for range 3 {
			if _, err := r.Ingest(t.Context(), id(30), f.next()); err != nil {
				t.Fatal(err)
			}
		}
		if err := r.Flush(t.Context()); err != nil {
			t.Fatal(err)
		}
		rcl6Lose(t, c, f, 3)
	}, func(t *testing.T, c *vfstest.Cut) error {
		r, err := rcl5dStart(t, c, 63, []byte{62}, func() {})
		if err == nil {
			_, err = r.Ingest(t.Context(), id(30), f.frames[2])
		}
		if err == nil && c.Hit {
			return vfstest.ErrCut
		}
		return err
	}, func(t *testing.T, c *vfstest.Cut) {
		places++
		if _, err := c.Stat(t.Context(), copyFile(f.stream, 3)); err != nil {
			return
		}
		frames++
		if _, err := c.Stat(t.Context(), lostRoot); err != nil {
			t.Errorf("frame 3 is back and there is no trace: %v", err)
		}
	})
	t.Logf("%d places, %d with the frame", places, frames)
	if frames == 0 {
		t.Error("this shows nothing")
	}
}

// Guard: a doubt on a disk that has no journal at all, which is what a loss of everything leaves, makes the trace. No
// test of 9957281b fails if noteAllNow does not make the directory by itself first.
func TestRcl6ADoubtOnAnEmptyDisk(t *testing.T) {
	c := rcl5eDisk(t)
	r := &Receiver{cfg: Config{Backend: c}, noted: map[record.OriginStream]bool{}, streams: map[record.OriginStream]*copyState{}}
	if err := r.NoteDoubt(t.Context()); err != nil {
		t.Fatal(err)
	}
	c.Crash()
	if _, err := c.Stat(t.Context(), lostRoot); err != nil {
		t.Error("no trace:", err)
	}
}
