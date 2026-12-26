package receiver

import (
	"context"
	"path"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

// An honest power cut is no damage (REVIEW-cl5-7.md, S5, and its warning for the cures of S2
// and S5). The power goes while this node writes a copy: the copy ends in the beginning of a
// frame, or of a seal, of any length. The same cut can have hit an own journal of this node;
// then the daemon opens its copies with EarlierUnknown, which repairs no cut end, and the copy
// stays closed. Either way there is no trace, in this start and in the next, and another copy
// takes its frames. The own journal at every byte is TestRcl7EveryCutOfAnOwnJournalIsNoDamage in
// normalnode; both together with the real daemons is TestCl5AnHonestPowerCutOfBoth in daemoncli.

// cl5CutCopy is a copy with whole frames that ends in rest, the beginning of the file name.
func cl5CutCopy(t *testing.T, whole int, name func(record.OriginStream) string, rest []byte, checkpoint bool) (*lab, *foreign) {
	t.Helper()
	l, f := cutLab(t, whole, twoEach)
	if checkpoint {
		l.flush()
	}
	put(t, l.sim, name(f.stream), rest, false)
	return l, f
}

// cl5NoTrace opens the node twice, with the own journals known or not, and asks that the cut
// copy made no trace and that another copy takes a frame.
func cl5NoTrace(t *testing.T, l *lab, f *foreign, ownCut bool, what string, size int) {
	t.Helper()
	for start := range 2 {
		cfg := l.rcv.cfg
		cfg.EarlierUnknown = ownCut
		r, err := Open(t.Context(), cfg)
		if err != nil {
			t.Fatalf("%s, %d bytes: %v", what, size, err)
		}
		st := r.Status(f.stream)
		if ownCut != (st.State == StateFailed) {
			t.Fatalf("%s, %d bytes, own journal cut %v: the copy is %+v, %v", what, size, ownCut, st, r.streams[f.stream].err)
		}
		g := newForeign(t, origins[1])
		for range start { // the frames that it has
			g.next()
		}
		reply, err := r.Ingest(t.Context(), id(30), g.next())
		if err != nil || reply.Action != Appended {
			t.Fatalf("%s, %d bytes, start %d: another copy answers %+v, %v", what, size, start, reply, err)
		}
		if _, err := l.sim.Stat(t.Context(), lostRoot); err == nil {
			t.Fatalf("%s, %d bytes, own journal cut %v, start %d: a power cut made a trace", what, size, ownCut, start)
		}
	}
}

func TestCl5APowerCutAtEveryByteOfACopyIsNoDamage(t *testing.T) {
	for _, ownCut := range []bool{false, true} {
		for _, whole := range []int{0, 1, 2, 4} { // the first frame, one within an instance, and one behind a seal
			_, f := cutLab(t, whole, twoEach)
			frame := f.frames[whole]
			for size := range frame {
				l, f := cl5CutCopy(t, whole, func(s record.OriginStream) string { return copyFile(s, whole+1) }, frame[:size], size%2 == 1)
				cl5NoTrace(t, l, f, ownCut, "a frame", size)
			}
		}
		for _, whole := range []int{2, 4} {
			seal := sealOf(t, twoEach, whole/2-1)
			for size := range seal {
				l, f := cl5CutCopy(t, whole, func(s record.OriginStream) string { return sealFile(s, whole/2-1) }, seal[:size], size%2 == 1)
				cl5NoTrace(t, l, f, ownCut, "a seal", size)
			}
		}
	}
}

// cl5Unlisted gives EIO for each listing of one directory, at most times times.
type cl5Unlisted struct {
	segment.Backend
	dir   string
	times *int
}

func (b cl5Unlisted) OpenDir(ctx context.Context, name string) (vfs.Dir, error) {
	if name == b.dir && *b.times > 0 {
		*b.times--
		return nil, syscall.EIO
	}
	return b.Backend.OpenDir(ctx, name)
}

// The directory of an origin's copies cannot be listed when the node starts (REVIEW-cl5-7.md, place 7 of
// the questions): its copies are not found, so nobody sees whether they lost. One failed listing is nothing; one
// that fails again is a doubt, with the trace before another copy takes a frame.
func TestCl5ADirectoryOfCopiesThatCannotBeListed(t *testing.T) {
	for times, trace := range map[int]bool{1: false, 1000: true} {
		c, f, g := rcl7Two(t)
		left := times
		r, err := starts(t, cl5Unlisted{c, path.Dir(replicaDirectory(f.stream)), &left}, 63, 62)
		if err != nil {
			t.Fatal(err)
		}
		reply, err := r.Ingest(t.Context(), id(30), g.next())
		c.Crash()
		_, none := c.Stat(t.Context(), lostRoot)
		took := err == nil && reply.Action == Appended
		if trace && took && none != nil || !trace && (!took || none == nil) {
			t.Errorf("%d failed listings: g took a frame: %v (%v); trace %v", times, took, err, none == nil)
		}
	}
}

// The other side of S5: an end that looks like one cut write is damage all the same if a checkpoint that this
// start can read confirms the frame that is cut, or a later one. The node synced that frame, so no power cut
// leaves half of it. With the own journals not all known the open repairs nothing, and the trace is made.
func TestCl5HalfOfAConfirmedFrameIsDamage(t *testing.T) {
	for _, ownCut := range []bool{false, true} {
		l, f := cutLab(t, 3, twoEach)
		l.flush() // the checkpoint names frame 3
		raw, err := readWhole(t.Context(), l.sim, copyFile(f.stream, 3))
		if err != nil {
			t.Fatal(err)
		}
		rcl5ePut(t, &vfstest.Cut{Simulator: l.sim, Left: -1}, copyFile(f.stream, 3), raw[:len(raw)/2])
		cfg := l.rcv.cfg
		cfg.EarlierUnknown = ownCut
		r, err := Open(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		g := newForeign(t, origins[1])
		reply, err := r.Ingest(t.Context(), id(30), g.next())
		if _, none := l.sim.Stat(t.Context(), lostRoot); err == nil && reply.Action == Appended && none != nil {
			t.Errorf("own journal cut %v: half of confirmed frame 3 is left (%+v), another copy took a frame, no trace", ownCut, r.Status(f.stream))
		}
	}
}
