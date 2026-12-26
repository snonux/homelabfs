package receiver

import (
	"context"
	"io/fs"
	"os"
	"strings"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

// Eighth review of cl5 (REVIEW-cl5-8.md): the cures of S2 to S7 on a disk that lost nothing. A trace is for good, so a
// healthy disk must not get one. The names with U are findings and red, the others are guards.

// rcl8Disk is a disk that answers an error in the place of fails; everything else is as it was.
type rcl8Disk struct {
	segment.Backend
	fails func(op, name string) error
}

func (d rcl8Disk) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	op := "open"
	if flag&os.O_CREATE != 0 {
		op = "create"
	}
	if err := d.fails(op, name); err != nil {
		return nil, err
	}
	return d.Backend.Open(ctx, name, flag, mode)
}

func (d rcl8Disk) Mkdir(ctx context.Context, name string, mode fs.FileMode) error {
	if _, err := d.Stat(ctx, name); err == nil {
		return fs.ErrExist // a full disk says that first
	}
	if err := d.fails("create", name); err != nil {
		return err
	}
	return d.Backend.Mkdir(ctx, name, mode)
}

func rcl8Trace(t *testing.T, l *lab) bool {
	t.Helper()
	_, err := l.sim.Stat(t.Context(), lostRoot)
	return err == nil
}

// rcl8CutAgain is a node after an honest power cut: its copy ends in half of frame 3, which nobody confirmed.
func rcl8CutAgain(t *testing.T) (*lab, *foreign) {
	t.Helper()
	l, f := cutLab(t, 2, segment.OriginLimits{})
	l.flush()
	put(t, l.sim, copyFile(f.stream, 3), f.frames[2][:150], true)
	return l, f
}

func rcl8Open(t *testing.T, l *lab, change func(*Config)) *Receiver {
	t.Helper()
	cfg := l.rcv.cfg
	change(&cfg)
	r, err := Open(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// U1. A power cut left half a frame, and the dataset is full when the node starts, so the half cannot be set aside. The
// open writes nothing at all, and noteDamaged calls the copy damaged: rolling is false, so an end that one cut write left
// counts as damage. The noting fails for want of room as well. Then somebody makes room, and the next new copy in the same
// start repeats it: the trace, on a disk that lost nothing.
func TestRcl8U1_APowerCutAndAFullDataset(t *testing.T) {
	for _, room := range []bool{true, false} {
		l, f := rcl8CutAgain(t)
		full := !room
		r := rcl8Open(t, l, func(c *Config) {
			c.Backend = rcl8Disk{l.sim, func(op, _ string) error {
				if full && op == "create" {
					return syscall.ENOSPC
				}
				return nil
			}}
		})
		if st := r.Status(f.stream).State; (st == StateOK) != room {
			t.Fatalf("room %v: the copy is %v", room, st)
		}
		full = false
		if _, err := r.Ingest(t.Context(), id(30), newForeign(t, origins[1]).next()); err != nil {
			t.Fatal(err)
		}
		if rcl8Trace(t, l) {
			t.Errorf("room %v: nothing was lost, and the disk has a trace: %v", room, r.streams[f.stream].err)
		}
	}
}

// U1b. The same start, and what it does to the other copies: none of them takes a frame until the next start, also with
// room again. Before cl5-traces only the cut copy was closed.
func TestRcl8U1b_TheOtherCopiesStayClosedWithRoomAgain(t *testing.T) {
	l, f := rcl8CutAgain(t)
	g := newForeign(t, origins[1])
	l.ingest(g.next())
	full := true
	r := rcl8Open(t, l, func(c *Config) {
		c.Backend = rcl8Disk{l.sim, func(op, _ string) error {
			if full && op == "create" {
				return syscall.ENOSPC
			}
			return nil
		}}
	})
	full = false
	if _, err := r.Ingest(t.Context(), id(30), g.next()); err != nil || r.Status(g.stream).State != StateOK {
		t.Errorf("f %v; g is healthy and there is room, and it is %v: %v, %v", r.Status(f.stream).State, r.Status(g.stream).State, r.streams[g.stream].err, err)
	}
}

// U2. The same power cut, and one read of the closure checkpoint fails while the copy is opened. The next one works.
func TestRcl8U2_APowerCutAndOneFailedReadOfTheStore(t *testing.T) {
	l, f := rcl8CutAgain(t)
	asked := 0
	r := rcl8Open(t, l, func(c *Config) {
		c.Covered = func(context.Context, record.OriginStream) (*record.NormalRef, error) {
			if asked++; asked == 1 {
				return nil, errNoStore
			}
			return nil, nil
		}
	})
	if rcl8Trace(t, l) {
		t.Errorf("one read failed, nothing was lost, and the disk has a trace: %v", r.streams[f.stream].err)
	}
}

// U3. An error that says nothing about the disk: the process has no file or memory left, or may not read. It fails twice,
// one look directly behind the other. The next start has all of it.
func TestRcl8U3_AnErrorThatIsNotTheDisks(t *testing.T) {
	for _, wrong := range []syscall.Errno{syscall.EMFILE, syscall.ENFILE, syscall.ENOMEM, syscall.EACCES} {
		l, f := cutLab(t, 2, segment.OriginLimits{})
		l.flush()
		r := rcl8Open(t, l, func(c *Config) {
			c.Backend = rcl8Disk{l.sim, func(op, name string) error {
				if op == "open" && strings.HasPrefix(name, replicaDirectory(f.stream)) {
					return wrong
				}
				return nil
			}}
		})
		if r.Status(f.stream).State != StateFailed {
			t.Fatal("the copy opens")
		}
		if rcl8Trace(t, l) {
			t.Errorf("%v: nothing was lost, and the disk has a trace", wrong)
		}
	}
}

// U5. The power goes within a write, and the disk keeps the length and zeros in the place of some bytes, as ext4 and xfs
// can (vfs.Tear, as in TestCutCopyTornByThePower). Nobody confirmed the frame.
func TestRcl8U5_APowerCutThatLeavesZeros(t *testing.T) {
	refused, traces := 0, 0
	for seed := range uint64(150) {
		sim, err := vfs.NewSimulator(vfs.Config{Seed: seed, DataLoss: vfs.Tear, NamespaceLoss: vfs.Keep})
		if err != nil {
			t.Fatal(err)
		}
		l, f := cutLabOn(t, sim, segment.OriginLimits{})
		c := &vfstest.Cut{Simulator: sim, Left: -1, Part: 1}
		r := rcl8Open(t, l, func(cfg *Config) { cfg.Backend = c })
		c.Left = 1 // the create works, the write is cut
		if _, err = r.Ingest(t.Context(), id(30), f.frames[2]); !c.Hit || err == nil {
			t.Fatalf("no cut: %v", err)
		}
		sim.Crash()
		l.open()
		if l.rcv.Status(f.stream).State == StateFailed {
			refused++
		}
		if rcl8Trace(t, l) {
			traces++
		}
	}
	if refused == 0 {
		t.Fatal("this shows nothing")
	}
	if traces > 0 {
		t.Errorf("150 power cuts within one write, nothing confirmed was lost: %d copies do not open, %d disks have a trace", refused, traces)
	}
}

// U6. Holds is asked for a frame that this copy never had, with the number of one that it has: the asker is wrong, or its
// disk. The copy is whole, and its node is marked for good.
func TestRcl8U6_HoldsIsAskedForAnotherFrame(t *testing.T) {
	l, f := cutLab(t, 3, segment.OriginLimits{})
	other, err := record.NormalReference(swapped(f, 3))
	if err != nil {
		t.Fatal(err)
	}
	if err := l.rcv.Holds(t.Context(), other); err == nil {
		t.Fatal("it holds another frame")
	}
	if err := l.rcv.Holds(t.Context(), f.refs(3)...); err != nil {
		t.Fatal(err)
	}
	if rcl8Trace(t, l) {
		t.Error("every frame of the copy is there and reads, and the disk has a trace")
	}
}

// Guard. The power goes at every step of a start that sets a cut end aside and takes two frames more, and the same cut hit
// an own journal, so the next start repairs no copy. No trace in it, nor in the one after.
func TestRcl8ACutAtEveryStepWithAnOwnJournalCut(t *testing.T) {
	for _, limit := range []segment.OriginLimits{{}, twoEach} {
		var l *lab
		var f *foreign
		vfstest.Sweep(t, func(t *testing.T, c *vfstest.Cut) {
			l, f = cutLabOn(t, c.Simulator, limit)
			put(t, l.sim, copyFile(f.stream, 3), f.frames[2][:150], true)
		}, func(t *testing.T, c *vfstest.Cut) error { return takesTwoMore(t, c, f) },
			func(t *testing.T, _ *vfstest.Cut) {
				for _, unknown := range []bool{true, true, false} {
					r := rcl8Open(t, l, func(c *Config) { c.EarlierUnknown = unknown })
					if rcl8Trace(t, l) {
						t.Fatalf("own journals unknown %v: a trace: %v", unknown, r.streams[f.stream].err)
					}
				}
			})
	}
}
