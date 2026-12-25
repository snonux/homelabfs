package receiver

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"strings"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

// Independent review of task 9d5, U1b: a copy whose last seal was cut off.

// A disk that writes the blocks of the seal in any order and may set its length first.
// Whatever opens has every frame and writes the very same seal; a refusal changes nothing.
func TestR9d5U1bEveryBlockPattern(t *testing.T) {
	const block = 8
	seal := sealOf(t, twoEach, 1)
	var whole, aside, refused int
	for n := 0; n <= len(seal)/block; n++ {
		for mask := range 1 << n {
			rest := bytes.Clone(seal[:n*block])
			for i := range n {
				if mask&(1<<i) == 0 {
					clear(rest[i*block : (i+1)*block])
				}
			}
			l, f := cutLab(t, 4, twoEach)
			put(t, l.sim, sealFile(f.stream, 1), rest, true)
			before := treeOf(t, l.sim, "replica-v3")
			l.open()
			st := l.rcv.Status(f.stream)
			switch {
			case bytes.Equal(rest, seal):
				whole++
				if st.State != StateOK || len(l.rcv.SetAside()) != 0 {
					t.Fatalf("whole: %+v", st)
				}
			case len(l.rcv.SetAside()) > 0:
				aside++
				if len(rest) == len(seal) || !bytes.HasPrefix(seal, rest) || st.State != StateOK || st.Through != 4 {
					t.Fatalf("%d blocks of %b: %+v", n, mask, st)
				}
				if rep := l.ingest(f.frames[4]); rep.Action != Appended {
					t.Fatalf("%+v", rep)
				}
				if got, err := readWhole(t.Context(), l.sim, sealFile(f.stream, 1)); err != nil || !bytes.Equal(got, seal) {
					t.Fatalf("another seal: %x, %v", got, err)
				}
			default:
				refused++
				if st.State != StateFailed || !maps.Equal(before, treeOf(t, l.sim, "replica-v3")) {
					t.Fatalf("%d blocks of %b: %+v, or the disk was changed", n, mask, st)
				}
			}
		}
	}
	t.Logf("%d whole, %d set aside, %d refused", whole, aside, refused)
	if whole != 1 || aside < len(seal)/block {
		t.Fatal("not what it should have met")
	}
}

// The disk is full at each change of the repair, once or from there on.
func TestR9d5U1bFullDiskAtEveryStep(t *testing.T) {
	rest := sealOf(t, twoEach, 0)[:41]
	for _, forever := range []bool{false, true} {
		for at := 1; ; at++ {
			l, f := cutLab(t, 2, twoEach)
			put(t, l.sim, sealFile(f.stream, 0), rest, true)
			b := &fullDisk{Backend: l.sim, at: at, forever: forever}
			_, err := openLimited(t, b, twoEach)
			if b.hit == "" {
				if err != nil || at < 5 {
					t.Fatalf("%d changes, %v", at-1, err)
				}
				break
			}
			if !errors.Is(err, syscall.ENOSPC) {
				t.Fatalf("change %d, %s: %v", at, b.hit, err)
			}
			there := 0
			for _, data := range treeOf(t, l.sim, "replica-v3") {
				if data == string(rest) {
					there++
				}
			}
			if there != 1 {
				t.Fatalf("change %d, %s: the cut bytes are there %d times", at, b.hit, there)
			}
			l.sim.Crash()
			l.open()
			if rep := l.ingest(f.frames[2]); rep.Action != Appended || rep.Through != 3 {
				t.Fatalf("change %d, %s, then room: %+v", at, b.hit, rep)
			}
		}
	}
}

// The last frame of an instance is cut and repaired, then the seal behind it, then the frame
// behind that. The power goes at every step of all of it.
func TestR9d5U1bFrameThenSealThenFrame(t *testing.T) {
	seal := sealOf(t, twoEach, 0)
	var f *foreign
	vfstest.Sweep(t, func(t *testing.T, c *vfstest.Cut) {
		l := newLab(t, segment.OriginLimits{})
		*l = lab{t: t, sim: c.Simulator, self: launchOf(selfNode), clock: l.clock, step: l.step, copyLimit: twoEach}
		mkdirs(t, l.sim, segment.OriginDirectory(ownStream()))
		l.open()
		f = newForeign(t, origins[0])
		f.limit = twoEach
		l.ingest(f.next())
		f.next()
		f.next()
		put(t, l.sim, copyFile(f.stream, 2), f.frames[1][:150], true)
	}, func(t *testing.T, c *vfstest.Cut) error {
		r, err := openLimited(t, c, twoEach)
		if err != nil {
			return err
		}
		if _, err = r.Ingest(t.Context(), id(30), f.frames[1]); err != nil {
			return err
		}
		if err := putOn(t.Context(), c, sealFile(f.stream, 0), seal[:50]); err != nil {
			return err
		}
		if r, err = openLimited(t, c, twoEach); err != nil {
			return err
		}
		_, err = r.Ingest(t.Context(), id(30), f.frames[2])
		return err
	}, func(t *testing.T, c *vfstest.Cut) {
		r, err := openLimited(t, c, twoEach)
		if err != nil {
			t.Fatal(err)
		}
		if st := r.Status(f.stream); st.State != StateOK || st.Through < 1 {
			t.Fatalf("%+v", st)
		}
		for _, frame := range f.frames {
			if _, err := r.Ingest(t.Context(), id(30), frame); err != nil {
				t.Fatal(err)
			}
		}
		if got, err := readWhole(t.Context(), c, sealFile(f.stream, 0)); err != nil || !bytes.Equal(got, seal) {
			t.Fatalf("another seal: %d bytes, %v", len(got), err)
		}
	})
}

// putOn writes the file name as a write that no sync followed.
func putOn(ctx context.Context, b segment.Backend, name string, data []byte) error {
	const create = 0o100 | 0o200 | 0o1 // O_CREATE, O_EXCL, O_WRONLY
	f, err := b.Open(ctx, name, create, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteAt(ctx, data, 0)
	return errors.Join(err, f.Close())
}

// An instance that is full by its bytes, to the last one, or with some to spare.
func TestR9d5U1bFullByBytes(t *testing.T) {
	_, f := cutLab(t, 3, segment.OriginLimits{})
	three := int64(len(f.frames[0]) + len(f.frames[1]) + len(f.frames[2]))
	for _, spare := range []int64{0, 1, 100} {
		limit := segment.OriginLimits{Instance: segment.Limits{Segments: 100, Bytes: three + spare}}
		l, f := cutLab(t, 3, limit)
		l.ingest(f.frames[3])
		seal, err := readWhole(t.Context(), l.sim, sealFile(f.stream, 0))
		if err != nil {
			t.Fatal(err)
		}
		for _, size := range []int{0, 32, 40, 79} {
			l, f := cutLab(t, 3, limit)
			put(t, l.sim, sealFile(f.stream, 0), seal[:size], true)
			l.flush()
			l.self.Incarnation = id(61)
			l.open()
			goesOn(t, l, f, 3, seal[:size])
			if got, err := readWhole(t.Context(), l.sim, sealFile(f.stream, 0)); err != nil || !bytes.Equal(got, seal) {
				t.Fatalf("spare %d, %d bytes: another seal, %v", spare, size, err)
			}
			// With the next frame there, the seal was whole once.
			l, f = cutLab(t, 3, limit)
			l.ingest(f.frames[3])
			put(t, l.sim, sealFile(f.stream, 0), seal[:size], true)
			l.open()
			if st := l.rcv.Status(f.stream); st.State != StateFailed || len(l.rcv.SetAside()) != 0 {
				t.Fatalf("spare %d, %d bytes, a frame behind: %+v", spare, size, st)
			}
		}
	}
}

// The limits change between the kill and the next start. The frames never suffer. With
// larger ones a seal that was whole once, with a frame behind it, passes for a cut one:
// the check for frames behind the instance is the limit alone.
func TestR9d5U1bOtherLimits(t *testing.T) {
	three := segment.OriginLimits{Instance: segment.Limits{Segments: 3, Bytes: 1 << 20}}
	seal := sealOf(t, twoEach, 0)
	for _, c := range []struct {
		whole, size int
		state       State
	}{{2, 20, StateOK}, {3, 20, StateOK}, {3, 32, StateOK}, {3, 40, StateFailed}} {
		l, f := cutLab(t, c.whole, twoEach)
		put(t, l.sim, sealFile(f.stream, 0), seal[:c.size], true)
		l.copyLimit = three
		l.open()
		st := l.rcv.Status(f.stream)
		t.Logf("%d frames, %d bytes of the seal: %+v, set aside %d", c.whole, c.size, st, len(l.rcv.SetAside()))
		if st.State != c.state {
			t.Errorf("%d frames, %d bytes: it is %+v now; correct the review", c.whole, c.size, st)
		}
		if st.State != StateOK {
			continue
		}
		for _, frame := range f.frames {
			if _, err := l.rcv.Ingest(t.Context(), id(30), frame); err != nil {
				t.Fatal(err)
			}
		}
		l.sim.Crash()
		l.open()
		if err := l.rcv.Holds(t.Context(), f.refs(len(f.frames))...); err != nil {
			t.Fatal(err)
		}
	}
}

// blindDisk cannot list the evidence.
type blindDisk struct{ segment.Backend }

func (b blindDisk) OpenDir(ctx context.Context, name string) (vfs.Dir, error) {
	if strings.Contains(name, "torn-evidence") {
		return nil, syscall.EIO
	}
	return b.Backend.OpenDir(ctx, name)
}

// The evidence beside a copy, which only the log needs, cannot be listed. The review found
// the whole copy refused for it (X3); now it opens, serves its frames and takes the next one,
// and the error is reported.
func TestR9d5U1bEvidenceThatCannotBeListed(t *testing.T) {
	l, f := cutLab(t, 2, twoEach)
	l.open()
	r, err := openLimited(t, blindDisk{l.sim}, twoEach)
	if err != nil {
		t.Fatal(err)
	}
	if st := r.Status(f.stream); st.State != StateOK || st.Through != 2 {
		t.Fatalf("%+v", st)
	}
	if err := r.Holds(t.Context(), f.refs(2)...); err != nil {
		t.Fatal(err)
	}
	if rep, err := r.Ingest(t.Context(), id(30), f.frames[2]); err != nil || rep.Through != 3 {
		t.Fatalf("%+v, %v", rep, err)
	}
	if kept := r.KeptAside(); len(kept) != 1 || !errors.Is(kept[0].Err, syscall.EIO) || kept[0].Files != 0 || kept[0].Stream != f.stream {
		t.Fatalf("the error is not told: %+v", kept)
	}
}

// The same as TestR9d5U1CutWhileALostCopyIsFilled, but the seal is cut.
func TestR9d5U1bSealCutWhileALostCopyIsFilled(t *testing.T) {
	l, f := cutLab(t, 3, segment.OriginLimits{})
	l.flush() // confirmed: 3
	first := l.own
	if err := l.sim.Unlink(t.Context(), copyFile(f.stream, 3)); err != nil {
		t.Fatal(err)
	}
	put(t, l.sim, sealFile(f.stream, 0), sealOf(t, twoEach, 0)[:30], true)
	cfg := l.rcv.cfg
	cfg.CopyLimits, cfg.Self.Incarnation = twoEach, id(61)
	cfg.Earlier = []*segment.OriginSource{first}
	stream := ownStream()
	stream.Journal = id(61)
	mkdirs(t, l.sim, segment.OriginDirectory(stream))
	own, err := segment.OpenRollingOriginSource(t.Context(), l.sim, stream, l.limit)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Own, cfg.OwnStream = own, stream
	r, err := Open(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	c := r.streams[f.stream]
	t.Logf("%v", c.err)
	if c.state != StateFailed || len(r.SetAside()) != 0 {
		t.Error("it opens now; correct the review")
	}
	if refused := r.Refused(); len(refused) != 1 || !errors.Is(refused[0].Err, segment.ErrCutConfirmed) {
		t.Errorf("the status cannot tell it from other damage: %+v", refused)
	}
}

// The same cut end in the node's own stream is refused as ever, and nothing is moved.
func TestR9d5U1bOwnStream(t *testing.T) {
	l, f := cutLab(t, 3, twoEach)
	seal, err := readWhole(t.Context(), l.sim, sealFile(f.stream, 0))
	if err != nil {
		t.Fatal(err)
	}
	dir := segment.OriginDirectory(f.stream)
	mkdirs(t, l.sim, dir)
	for n := range 2 {
		put(t, l.sim, strings.Replace(copyFile(f.stream, n+1), "replica-v3", "origin-v3", 1), f.frames[n], true)
	}
	put(t, l.sim, strings.Replace(sealFile(f.stream, 0), "replica-v3", "origin-v3", 1), seal[:40], true)
	before := treeOf(t, l.sim, "origin-v3")
	if _, err := segment.OpenRollingOriginSource(t.Context(), l.sim, f.stream, twoEach); !errors.Is(err, segment.ErrCorrupt) {
		t.Errorf("the own stream: %v", err)
	}
	if !maps.Equal(before, treeOf(t, l.sim, "origin-v3")) {
		t.Error("the disk was changed")
	}
}
