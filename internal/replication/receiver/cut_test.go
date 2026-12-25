package receiver

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"maps"
	"os"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

// Task 9d5, finding U1: a copy whose last frame a kill cut off within its write opens
// again, and nothing else that is wrong with a copy is taken for that.

// twoEach lets every third frame begin an instance and seal the one before.
var twoEach = segment.OriginLimits{Instance: segment.Limits{Segments: 2, Bytes: 1 << 20}}

func copyFile(s record.OriginStream, n int) string {
	return fmt.Sprintf("%s/s%020d.hfsn", replicaDirectory(s), n)
}

// put writes data as the file name, as a write that no sync followed; synced adds them.
func put(t *testing.T, b segment.Backend, name string, data []byte, synced bool) {
	t.Helper()
	ctx := t.Context()
	f, err := b.Open(ctx, name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err == nil && len(data) > 0 {
		_, err = f.WriteAt(ctx, data, 0)
	}
	if err == nil && synced {
		err = f.Sync(ctx)
	}
	if err == nil && synced {
		err = b.SyncDir(ctx, name[:strings.LastIndex(name, "/")])
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

// treeOf returns every file below dir with its bytes.
func treeOf(t *testing.T, b segment.Backend, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	names, err := listNames(t.Context(), b, dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		path := dir + "/" + name
		info, err := b.Stat(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode.IsDir() {
			maps.Copy(out, treeOf(t, b, path))
			continue
		}
		data, err := readWhole(t.Context(), b, path)
		if err != nil {
			t.Fatal(err)
		}
		out[path] = string(data)
	}
	return out
}

func (f *foreign) refs(to int) (out []record.NormalRef) {
	for n := 1; n <= to; n++ {
		out = append(out, f.ref(n))
	}
	return out
}

// cutLab has whole frames 1 to whole in the copy, and one frame more that it never got.
func cutLab(t *testing.T, whole int, limit segment.OriginLimits) (*lab, *foreign) {
	t.Helper()
	l := newLab(t, segment.OriginLimits{})
	l.copyLimit = limit
	l.open()
	f := newForeign(t, origins[0])
	for range whole {
		l.ingest(f.next())
	}
	if whole == 0 {
		if _, err := l.rcv.Need(t.Context(), f.stream); err != nil {
			t.Fatal(err)
		}
	}
	f.next()
	return l, f
}

// goesOn: the copy ends at whole, has those frames, says what it set aside, takes the
// frame that was cut off again and one more, and has all of it after a power loss.
func goesOn(t *testing.T, l *lab, f *foreign, whole int, rest []byte) {
	t.Helper()
	if st := l.rcv.Status(f.stream); st.State != StateOK || st.Through != uint64(whole) {
		t.Fatalf("%d bytes of frame %d: %+v", len(rest), whole+1, st)
	}
	if whole > 0 {
		if err := l.rcv.Holds(t.Context(), f.refs(whole)...); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.rcv.Holds(t.Context(), f.ref(whole+1)); err == nil {
		t.Fatal("the frame that was cut off counts")
	}
	aside := l.rcv.SetAside()
	if len(aside) != 1 || aside[0].Stream != f.stream || aside[0].Sequence != uint64(whole+1) || aside[0].Length != uint64(len(rest)) {
		t.Fatalf("set aside: %+v", aside)
	}
	if got, err := readWhole(t.Context(), l.sim, aside[0].Path); err != nil || !bytes.Equal(got, rest) || !strings.HasPrefix(aside[0].Path, "replica-v3/torn-evidence/") {
		t.Fatalf("%s: %d bytes, %v", aside[0].Path, len(got), err)
	}
	if rep := l.ingest(f.frames[whole]); rep.Action != Appended || rep.Through != uint64(whole+1) {
		t.Fatalf("the frame again: %+v", rep)
	}
	if len(f.frames) == whole+1 {
		f.next()
	}
	if rep := l.ingest(f.frames[whole+1]); rep.Action != Appended {
		t.Fatalf("the next frame: %+v", rep)
	}
	l.sim.Crash()
	l.open()
	if err := l.rcv.Holds(t.Context(), f.refs(whole+2)...); err != nil || len(l.rcv.SetAside()) != 0 {
		t.Fatalf("after a power loss: %v, set aside %v", err, l.rcv.SetAside())
	}
	if got, err := readWhole(t.Context(), l.sim, aside[0].Path); err != nil || !bytes.Equal(got, rest) {
		t.Fatalf("what was set aside, after a power loss: %d bytes, %v", len(got), err)
	}
}

// A kill at every byte of the last frame: the first frame of the copy, one within an
// instance, and the first after a sealed instance.
func TestCutCopyAtEveryByte(t *testing.T) {
	for _, whole := range []int{0, 1, 2, 3} {
		t.Run(fmt.Sprint(whole, " before it"), func(t *testing.T) {
			_, f := cutLab(t, whole, twoEach)
			for size := range f.frames[whole] {
				l, f := cutLab(t, whole, twoEach)
				put(t, l.sim, copyFile(f.stream, whole+1), f.frames[whole][:size], false)
				l.open()
				goesOn(t, l, f, whole, f.frames[whole][:size])
			}
		})
	}
}

// The word of an earlier checkpoint covers only frames before the cut.
func TestCutCopyAfterACheckpoint(t *testing.T) {
	l, f := cutLab(t, 3, twoEach)
	l.flush()
	put(t, l.sim, copyFile(f.stream, 4), f.frames[3][:100], false)
	l.self.Incarnation = id(61)
	l.open()
	goesOn(t, l, f, 3, f.frames[3][:100])
}

// The same frame is cut off at the same byte again and again, as in a loop of kills.
func TestCutCopyTwiceAtTheSameByte(t *testing.T) {
	for _, size := range []int{0, 90} {
		l, f := cutLab(t, 2, twoEach)
		for range 3 {
			put(t, l.sim, copyFile(f.stream, 3), f.frames[2][:size], false)
			l.open()
		}
		goesOn(t, l, f, 2, f.frames[2][:size])
	}
}

// The power goes at every step of the open that sets the cut frame aside, and of the
// writes after it. At each the bytes are there, and the next open comes to the same end.
// All frames are in one instance, or the last of them needs a seal before it, which is
// then cut off as well (cut_seal_test.go).
func TestCutCopyCutAgainAnywhere(t *testing.T) {
	const size = 150
	for _, limit := range []segment.OriginLimits{{}, {Instance: segment.Limits{Segments: 3, Bytes: 1 << 20}}} {
		var f *foreign
		vfstest.Sweep(t, func(t *testing.T, c *vfstest.Cut) {
			var l *lab
			l, f = cutLabOn(t, c.Simulator, limit)
			put(t, l.sim, copyFile(f.stream, 3), f.frames[2][:size], true)
		}, func(t *testing.T, c *vfstest.Cut) error { return takesTwoMore(t, c, f) },
			func(t *testing.T, c *vfstest.Cut) {
				goesOnAfterTheCut(t, c, f, "/s00000000000000000003.", f.frames[2][:size])
			})
	}
}

// takesTwoMore opens the copies, and f's takes the frames 3 and 4.
func takesTwoMore(t *testing.T, b segment.Backend, f *foreign) error {
	r, err := openLimited(t, b, f.limit)
	if err != nil {
		return err
	}
	for _, n := range []int{2, 3} {
		if n == len(f.frames) {
			f.next()
		}
		if _, err := r.Ingest(t.Context(), id(30), f.frames[n]); err != nil {
			return err
		}
	}
	return nil
}

// goesOnAfterTheCut: the next open has two frames or more, takes all of f, and the evidence
// file whose name has part has the bytes rest.
func goesOnAfterTheCut(t *testing.T, c *vfstest.Cut, f *foreign, part string, rest []byte) {
	t.Helper()
	r, err := openLimited(t, c, f.limit)
	if err != nil {
		t.Fatal(err)
	}
	st := r.Status(f.stream)
	if st.State != StateOK || st.Through < 2 {
		t.Fatalf("%+v", st)
	}
	if err := r.Holds(t.Context(), f.refs(int(st.Through))...); err != nil {
		t.Fatal(err)
	}
	if len(f.frames) == 3 {
		f.next()
	}
	for _, frame := range f.frames {
		if _, err := r.Ingest(t.Context(), id(30), frame); err != nil {
			t.Fatal(err)
		}
	}
	for name, data := range treeOf(t, c.Simulator, "replica-v3/torn-evidence") {
		if strings.Contains(name, part) && data == string(rest) {
			return
		}
	}
	t.Fatal("what was cut off is gone")
}

// The power goes within the write of a frame, and the disk keeps some of its bytes and
// zeros for others. The copy opens if what is there is the beginning of the frame. If the
// zeros begin before the end of the identity it is refused and nothing changes.
func TestCutCopyTornByThePower(t *testing.T) {
	opened, refused := 0, 0
	for seed := range uint64(150) {
		sim, err := vfs.NewSimulator(vfs.Config{Seed: seed, DataLoss: vfs.Tear, NamespaceLoss: vfs.Keep})
		if err != nil {
			t.Fatal(err)
		}
		l, f := cutLabOn(t, sim, segment.OriginLimits{})
		c := &vfstest.Cut{Simulator: sim, Left: -1, Part: 1}
		cfg := l.rcv.cfg
		cfg.Backend = c
		if l.rcv, err = Open(t.Context(), cfg); err != nil {
			t.Fatal(err)
		}
		c.Left = 1 // the create works, the write is cut
		if _, err = l.rcv.Ingest(t.Context(), id(30), f.frames[2]); !c.Hit || err == nil {
			t.Fatalf("no cut: %v", err)
		}
		sim.Crash()
		rest, err := readWhole(t.Context(), sim, copyFile(f.stream, 3))
		if err != nil {
			t.Fatal(err)
		}
		before := treeOf(t, sim, "replica-v3")
		l.open()
		if len(l.rcv.SetAside()) > 0 {
			opened++
			goesOn(t, l, f, 2, rest)
			continue
		}
		refused++
		if bytes.HasPrefix(f.frames[2], rest) || l.rcv.Status(f.stream).State != StateFailed || !maps.Equal(before, treeOf(t, sim, "replica-v3")) {
			t.Fatalf("seed %d: %d bytes, %+v", seed, len(rest), l.rcv.Status(f.stream))
		}
	}
	if opened < 10 || refused < 10 {
		t.Fatalf("%d opened, %d refused", opened, refused)
	}
}

func cutLabOn(t *testing.T, sim *vfs.Simulator, limit segment.OriginLimits) (*lab, *foreign) {
	t.Helper()
	mkdirs(t, sim, segment.OriginDirectory(ownStream()))
	l := &lab{t: t, sim: sim, self: launchOf(selfNode), clock: time.Unix(1000, 0), step: time.Hour, copyLimit: limit}
	l.open()
	f := newForeign(t, origins[0])
	f.limit = limit
	l.ingest(f.next())
	l.ingest(f.next())
	f.next()
	return l, f
}

// openOn is lab.open over a disk that fails. An error of the copy is returned too.
func openOn(t *testing.T, b segment.Backend) (*Receiver, error) {
	return openLimited(t, b, segment.OriginLimits{})
}

func openLimited(t *testing.T, b segment.Backend, limit segment.OriginLimits) (*Receiver, error) {
	own, err := segment.OpenRollingOriginSource(t.Context(), b, ownStream(), segment.OriginLimits{})
	if err != nil {
		return nil, err
	}
	r, err := Open(t.Context(), Config{Backend: b, Self: launchOf(selfNode), Authority: authority(), Volume: id(2), Own: own, OwnStream: ownStream(), CopyLimits: limit})
	if err != nil {
		return nil, err
	}
	for _, c := range r.streams {
		if c.err != nil {
			return nil, c.err
		}
	}
	return r, nil
}

// swapped is frame n of f with another operation: whole, valid and not the one it was.
func swapped(f *foreign, n int) []byte {
	r := f.record(uint64(n))
	r.Operation = id(99)
	return f.encode(r)
}

// What is not surely the cut end of a write is refused as before, with the error of
// before, and no byte on the disk changes.
func TestCutCopyRefusesOtherDamage(t *testing.T) {
	const size = 150
	last := func(f *foreign) []byte { return bytes.Clone(f.frames[3]) }
	put4 := func(t *testing.T, l *lab, f *foreign, data []byte) {
		put(t, l.sim, copyFile(f.stream, 4), data, true)
	}
	for name, damage := range map[string]func(t *testing.T, l *lab, f *foreign){
		"whole length, one wrong byte": func(t *testing.T, l *lab, f *foreign) { b := last(f); b[180] ^= 1; put4(t, l, f, b) },
		"whole length, zeros at the end": func(t *testing.T, l *lab, f *foreign) {
			b := last(f)
			clear(b[size:])
			put4(t, l, f, b)
		},
		"one byte too many":        func(t *testing.T, l *lab, f *foreign) { put4(t, l, f, append(last(f), 0)) },
		"zeros for the beginning":  func(t *testing.T, l *lab, f *foreign) { put4(t, l, f, make([]byte, 20)) },
		"zeros within the version": func(t *testing.T, l *lab, f *foreign) { put4(t, l, f, append(last(f)[:8], make([]byte, 6)...)) },
		"zeros within the identity": func(t *testing.T, l *lab, f *foreign) {
			put4(t, l, f, append(last(f)[:60], make([]byte, 90)...))
		},
		"of another stream": func(t *testing.T, l *lab, f *foreign) {
			g := newForeign(t, origins[1])
			for range 4 {
				g.next()
			}
			put4(t, l, f, g.frames[3][:size])
		},
		"of another sequence": func(t *testing.T, l *lab, f *foreign) { put4(t, l, f, f.frames[1][:size]) },
		"whole, only the lengths are wrong": func(t *testing.T, l *lab, f *foreign) {
			b := last(f)
			binary.BigEndian.PutUint32(b[16:], uint32(len(b)+64))
			binary.BigEndian.PutUint32(b[20:], uint32(len(b)+64-28))
			put4(t, l, f, b)
		},
		"whole frames behind it": func(t *testing.T, l *lab, f *foreign) {
			put4(t, l, f, last(f)[:size])
			put(t, l.sim, copyFile(f.stream, 5), f.next(), true)
		},
		"a second one before it": func(t *testing.T, l *lab, f *foreign) {
			put4(t, l, f, last(f)[:size])
			put(t, l.sim, copyFile(f.stream, 3), f.frames[2][:size], true)
		},
		"in a sealed instance": func(t *testing.T, l *lab, f *foreign) {
			put(t, l.sim, copyFile(f.stream, 2), f.frames[1][:size], true)
		},
		"the last of a sealed instance": func(t *testing.T, l *lab, f *foreign) {
			if err := l.sim.Unlink(t.Context(), copyFile(f.stream, 3)); err != nil {
				t.Fatal(err)
			}
			put(t, l.sim, copyFile(f.stream, 2), f.frames[1][:size], true)
		},
		"a frame before it is missing": func(t *testing.T, l *lab, f *foreign) {
			if err := l.sim.Unlink(t.Context(), copyFile(f.stream, 3)); err != nil {
				t.Fatal(err)
			}
			put4(t, l, f, last(f)[:size])
		},
		"this node confirmed it": func(t *testing.T, l *lab, f *foreign) {
			l.ingest(f.frames[3])
			l.flush()
			put4(t, l, f, last(f)[:size])
		},
		"another frame than confirmed before it": func(t *testing.T, l *lab, f *foreign) {
			l.flush()
			put(t, l.sim, copyFile(f.stream, 3), swapped(f, 3), true)
			put4(t, l, f, last(f)[:size])
		},
	} {
		t.Run(name, func(t *testing.T) {
			l, f := cutLab(t, 3, twoEach)
			damage(t, l, f)
			before := treeOf(t, l.sim, "replica-v3")
			_, today := segment.OpenRollingOriginSource(t.Context(), l.rcv.copies, f.stream, twoEach)
			if today == nil {
				t.Fatal("the plain open takes it")
			}
			l.open()
			if name == "this node confirmed it" { // it opens as lost, without the cut frame
				l.lostAsItIs(f, LostCopy{Stream: f.stream, Through: 3, Confirmed: 4, Cut: true}, before)
				return
			}
			l.refusedAsToday(f, today, before)
		})
	}
}

// lostAsItIs: the one lost copy is open, nobody may rest on it, and no byte changed.
func (l *lab) lostAsItIs(f *foreign, want LostCopy, before map[string]string) {
	l.t.Helper()
	if got := l.rcv.Lost(); len(got) != 1 || got[0] != want {
		l.t.Fatalf("lost: %+v; want %+v; %+v, %v", got, want, l.rcv.Status(f.stream), l.rcv.streams[f.stream].err)
	}
	if aside := l.rcv.SetAside(); len(aside) != 0 {
		l.t.Fatalf("set aside: %+v", aside)
	}
	if err := l.rcv.Holds(l.t.Context(), f.ref(1)); !errors.Is(err, ErrCopyUnusable) {
		l.t.Fatalf("somebody may rest on it: %v", err)
	}
	if refused := l.rcv.Refused(); len(refused) != 1 || refused[0].Stream != f.stream {
		l.t.Fatalf("refused: %+v", refused)
	}
	if !maps.Equal(before, treeOf(l.t, l.sim, "replica-v3")) {
		l.t.Fatal("the disk was changed")
	}
}

func (l *lab) refusedAsToday(f *foreign, today error, before map[string]string) {
	l.t.Helper()
	c := l.rcv.streams[f.stream]
	if c.state != StateFailed || c.err == nil || !strings.HasPrefix(c.err.Error(), today.Error()) || len(l.rcv.SetAside()) != 0 {
		l.t.Fatalf("state %d, %v, set aside %v; the plain open says %v", c.state, c.err, l.rcv.SetAside(), today)
	}
	if err := l.rcv.Holds(l.t.Context(), f.ref(1)); err == nil {
		l.t.Fatal("a refused copy has frames")
	}
	if _, err := l.rcv.Ingest(l.t.Context(), id(30), f.frames[3]); err == nil {
		l.t.Fatal("a refused copy takes a frame")
	}
	if after := treeOf(l.t, l.sim, "replica-v3"); !maps.Equal(before, after) {
		l.t.Fatal("the disk was changed")
	}
}

// The cut frame stays where it is while this node cannot know what it confirmed, and
// while the place it would go to holds something else.
func TestCutCopyStaysWithoutItsEvidence(t *testing.T) {
	ctx := t.Context()
	l, f := cutLab(t, 3, twoEach)
	rest := f.frames[3][:150]
	put(t, l.sim, copyFile(f.stream, 4), rest, true)
	_, today := segment.OpenRollingOriginSource(ctx, l.rcv.copies, f.stream, twoEach)
	before := treeOf(t, l.sim, "replica-v3")
	cfg := l.rcv.cfg
	cfg.EarlierUnknown = true
	r, err := Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	l.rcv = r
	l.refusedAsToday(f, today, before)

	seen, err := segment.InspectOriginSource(ctx, l.rcv.copies, f.stream, twoEach)
	if err != nil {
		t.Fatal(err)
	}
	at := l.rcv.copies.rewrite(segment.TornEvidencePath(*seen.Torn))
	mkdirs(t, l.sim, at[:strings.LastIndex(at, "/")])
	put(t, l.sim, at, []byte("something else"), true)
	before = treeOf(t, l.sim, "replica-v3")
	l.open()
	l.refusedAsToday(f, today, before)
}
