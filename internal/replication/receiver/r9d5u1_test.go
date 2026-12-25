package receiver

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"maps"
	"strings"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/segment"
)

// Independent review of task 9d5, finding U1: a copy whose last frame was cut off.

// A disk that writes the blocks of one file in any order and may set its length first:
// every length in blocks, with every choice of blocks that came and blocks that are zeros.
// No synced frame is lost, no such end counts as a frame unless all of it is there, and a
// refusal changes nothing.
func TestR9d5U1EveryBlockPattern(t *testing.T) {
	const block = 64
	var aside, refused, refusedFull, whole int
	_, f := cutLab(t, 2, segment.OriginLimits{})
	size := len(f.frames[2])
	blocks := (size + block - 1) / block
	for n := 1; n <= blocks; n++ {
		for mask := range 1 << n {
			l, f := cutLab(t, 2, segment.OriginLimits{})
			rest := bytes.Clone(f.frames[2][:min(n*block, size)])
			for i := range n {
				if mask&(1<<i) == 0 {
					clear(rest[i*block : min((i+1)*block, len(rest))])
				}
			}
			put(t, l.sim, copyFile(f.stream, 3), rest, true)
			before := treeOf(t, l.sim, "replica-v3")
			l.open()
			st := l.rcv.Status(f.stream)
			switch {
			case bytes.Equal(rest, f.frames[2]):
				whole++
				if st.State != StateOK || st.Through != 3 {
					t.Fatalf("whole: %+v", st)
				}
			case len(l.rcv.SetAside()) > 0:
				aside++
				if len(rest) == size {
					t.Fatalf("blocks %d of %b: a frame of full length is set aside", n, mask)
				}
				goesOn(t, l, f, 2, rest)
			default:
				refused++
				if len(rest) == size {
					refusedFull++
				}
				if st.State != StateFailed || !maps.Equal(before, treeOf(t, l.sim, "replica-v3")) {
					t.Fatalf("blocks %d of %b: %+v, or the disk was changed", n, mask, st)
				}
			}
		}
	}
	t.Logf("%d whole, %d set aside, %d refused (%d of full length)", whole, aside, refused, refusedFull)
	if whole != 1 || aside == 0 || refusedFull != 1<<blocks-1 {
		t.Fatal("not what it should have met")
	}
}

// fullDisk refuses the change number at, or every one from there on.
type fullDisk struct {
	segment.Backend
	at      int
	forever bool
	hit     string
}

func (b *fullDisk) change(what string) error {
	b.at--
	if b.at == 0 || b.at < 0 && b.forever {
		if b.hit == "" {
			b.hit = what
		}
		return syscall.ENOSPC
	}
	return nil
}

func (b *fullDisk) Mkdir(ctx context.Context, name string, mode fs.FileMode) error {
	if _, err := b.Stat(ctx, name); err != nil && strings.Contains(name, "torn-evidence") {
		if err := b.change("mkdir"); err != nil {
			return err
		}
	}
	return b.Backend.Mkdir(ctx, name, mode)
}

func (b *fullDisk) Rename(ctx context.Context, from, to string) error {
	if err := b.change("rename"); err != nil {
		return err
	}
	return b.Backend.Rename(ctx, from, to)
}

func (b *fullDisk) SyncDir(ctx context.Context, name string) error {
	if strings.Contains(name, "torn-evidence") {
		if err := b.change("syncdir"); err != nil {
			return err
		}
	}
	return b.Backend.SyncDir(ctx, name)
}

// The disk is full at each change of the repair. The copy stays refused, its frames and the
// cut bytes are there, and the open after there is room again repairs it.
func TestR9d5U1FullDiskAtEveryStep(t *testing.T) {
	const size = 150
	hits := map[string]int{}
	for _, forever := range []bool{false, true} {
		for at := 1; ; at++ {
			l, f := cutLab(t, 2, segment.OriginLimits{})
			rest := f.frames[2][:size]
			put(t, l.sim, copyFile(f.stream, 3), rest, true)
			b := &fullDisk{Backend: l.sim, at: at, forever: forever}
			_, err := openOn(t, b)
			if b.hit == "" {
				if err != nil || at < 5 {
					t.Fatalf("%d changes, %v", at-1, err)
				}
				break
			}
			hits[b.hit]++
			if !errors.Is(err, syscall.ENOSPC) {
				t.Fatalf("change %d, %s: %v", at, b.hit, err)
			}
			there := 0
			for name, data := range treeOf(t, l.sim, "replica-v3") {
				if data == string(rest) && (strings.Contains(name, "torn-evidence") || name == copyFile(f.stream, 3)) {
					there++
				}
			}
			if there != 1 {
				t.Fatalf("change %d, %s: the cut bytes are there %d times", at, b.hit, there)
			}
			l.sim.Crash()
			l.open()
			if st := l.rcv.Status(f.stream); st.State != StateOK || st.Through != 2 {
				t.Fatalf("change %d, %s, then room: %+v", at, b.hit, st)
			}
			if rep := l.ingest(f.frames[2]); rep.Action != Appended {
				t.Fatalf("change %d, %s, then room: %+v", at, b.hit, rep)
			}
		}
	}
	t.Logf("%v", hits)
}

// What was set aside is not compared with the frame that comes for its place. Another
// frame with that sequence is taken without a word; over a whole one it is a conflict.
func TestR9d5U1AnotherFrameForThePlace(t *testing.T) {
	for _, cut := range []bool{true, false} {
		l, f := cutLab(t, 2, segment.OriginLimits{})
		other := swapped(f, 3)
		rest := f.frames[2]
		if cut {
			rest = rest[:200]
		}
		if bytes.HasPrefix(other, rest) {
			t.Fatal("the other frame begins alike")
		}
		put(t, l.sim, copyFile(f.stream, 3), rest, true)
		l.open()
		rep := l.ingest(other)
		t.Logf("cut %v: action %d, state %d", cut, rep.Action, l.rcv.Status(f.stream).State)
		if want := map[bool]Action{true: Appended, false: Conflict}[cut]; rep.Action != want {
			t.Errorf("cut %v: %+v", cut, rep)
		}
	}
}

// A copy lost whole frames that an earlier launch confirmed. It goes on, gets them again,
// and a kill cuts one of those writes. The review found that the next launch refused the
// copy, because the earlier launch confirmed a frame of that number. Now it opens as lost and
// the cut frame stays (condition 4 of slice 6c5b; lost_test.go has the way back).
func TestR9d5U1CutWhileALostCopyIsFilled(t *testing.T) {
	l, f := cutLab(t, 5, segment.OriginLimits{})
	l.flush() // confirmed: 5
	first := l.own
	for _, n := range []int{4, 5} {
		if err := l.sim.Unlink(t.Context(), copyFile(f.stream, n)); err != nil {
			t.Fatal(err)
		}
	}
	l.relaunch(61, first)
	if lost := l.rcv.Lost(); len(lost) != 1 || lost[0].Through != 3 {
		t.Fatalf("%+v", lost)
	}
	l.flush() // 3
	second := l.own
	put(t, l.sim, copyFile(f.stream, 4), f.frames[3][:150], false)
	l.relaunch(62, first, second)
	st := l.rcv.Status(f.stream)
	t.Logf("%+v, set aside %d: %v", st, len(l.rcv.SetAside()), l.rcv.streams[f.stream].err)
	if st.State != StateLost || st.Through != 3 || len(l.rcv.SetAside()) != 0 {
		t.Error("it is not open as lost")
	}
	if _, err := l.sim.Stat(t.Context(), copyFile(f.stream, 4)); err != nil {
		t.Error(err)
	}
}

// The repair is told once. If the process ends between the move and the report, the next
// open finds a whole copy and says nothing, although the bytes were set aside.
func TestR9d5U1MovedButNeverTold(t *testing.T) {
	l, f := cutLab(t, 2, segment.OriginLimits{})
	put(t, l.sim, copyFile(f.stream, 3), f.frames[2][:150], true)
	l.open() // it moves; its caller is killed before the report
	if len(l.rcv.SetAside()) != 1 {
		t.Fatal("nothing was moved")
	}
	l.sim.Crash()
	l.open()
	if n := len(l.rcv.SetAside()); n != 0 {
		t.Errorf("the second open says %d; correct the review", n)
	}
	if n := len(treeOf(t, l.sim, "replica-v3/torn-evidence")); n != 1 {
		t.Errorf("%d files set aside", n)
	}
}
