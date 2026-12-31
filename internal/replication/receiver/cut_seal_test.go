package receiver

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

// Task 9d5, U1b: a copy whose last seal a kill cut off within its write opens again, and
// nothing else that is wrong with a seal is taken for that.

func sealFile(s record.OriginStream, index int) string {
	return fmt.Sprintf("%s/x%020d.seal", replicaDirectory(s), index)
}

// sealOf is the seal that instance index of f gets under limit.
func sealOf(t *testing.T, limit segment.OriginLimits, index int) []byte {
	t.Helper()
	l, f := cutLab(t, limit.Instance.Segments*(index+1)+1, limit)
	data, err := readWhole(t.Context(), l.sim, sealFile(f.stream, index))
	if err != nil || len(data) != segment.OriginSealSize {
		t.Fatalf("%d bytes, %v", len(data), err)
	}
	return data
}

// sealGoesOn is goesOn for a cut seal: the frame behind it was never begun. It was written
// again as it had to be.
func sealGoesOn(t *testing.T, l *lab, f *foreign, whole int, rest []byte) {
	t.Helper()
	if aside := l.rcv.SetAside(); len(aside) != 1 || !aside[0].Seal {
		t.Fatalf("set aside: %+v; %v", aside, l.rcv.streams[f.stream].err)
	}
	goesOn(t, l, f, whole, rest)
	index := whole/l.copyLimit.Instance.Segments - 1
	if got, err := readWhole(t.Context(), l.sim, sealFile(f.stream, index)); err != nil || !bytes.Equal(got, sealOf(t, l.copyLimit, index)) {
		t.Fatalf("the seal again: %d bytes, %v", len(got), err)
	}
}

// A kill at every byte of the seal, of the first instance and of a later one, without a
// checkpoint and with one that covers every frame.
func TestCutSealAtEveryByte(t *testing.T) {
	for _, whole := range []int{2, 4} {
		seal := sealOf(t, twoEach, whole/2-1)
		for size := range seal {
			l, f := cutLab(t, whole, twoEach)
			if size%2 == 1 {
				l.flush()
			}
			put(t, l.sim, sealFile(f.stream, whole/2-1), seal[:size], false)
			l.open()
			sealGoesOn(t, l, f, whole, seal[:size])
		}
	}
}

// The same seal is cut off at the same byte again and again.
func TestCutSealTwiceAtTheSameByte(t *testing.T) {
	seal := sealOf(t, twoEach, 0)
	for _, size := range []int{0, 40} {
		l, f := cutLab(t, 2, twoEach)
		for range 3 {
			put(t, l.sim, sealFile(f.stream, 0), seal[:size], false)
			l.open()
		}
		sealGoesOn(t, l, f, 2, seal[:size])
	}
}

// The seal is cut off, and then the first frame behind the new one.
func TestCutSealThenTheFrameBehindIt(t *testing.T) {
	seal := sealOf(t, twoEach, 0)
	l, f := cutLab(t, 2, twoEach)
	put(t, l.sim, sealFile(f.stream, 0), seal[:33], false)
	l.open()
	put(t, l.sim, sealFile(f.stream, 0), seal, true)
	put(t, l.sim, copyFile(f.stream, 3), f.frames[2][:70], false)
	l.open()
	if kept := l.rcv.KeptAside(); len(kept) != 1 || kept[0].Files != 1 {
		t.Fatalf("kept %+v", kept)
	}
	goesOn(t, l, f, 2, f.frames[2][:70])
}

// The power goes at every step of the open that sets the cut seal aside, and of the writes
// after it, a new seal among them. No whole frame is lost at any, the bytes are there, and
// the next open comes to the same end.
func TestCutSealCutAgainAnywhere(t *testing.T) {
	rest := sealOf(t, twoEach, 0)[:50]
	var f *foreign
	vfstest.Sweep(t, func(t *testing.T, c *vfstest.Cut) {
		var l *lab
		l, f = cutLabOn(t, c.Simulator, twoEach)
		put(t, l.sim, sealFile(f.stream, 0), rest, true)
	}, func(t *testing.T, c *vfstest.Cut) error { return takesTwoMore(t, c, f) },
		func(t *testing.T, c *vfstest.Cut) { goesOnAfterTheCut(t, c, f, "/x00000000000000000000.", rest) })
}

// The power goes within the write of a seal, and the disk keeps some of its bytes and
// zeros for others. Only a beginning of the seal is taken for one.
func TestCutSealTornByThePower(t *testing.T) {
	seal := sealOf(t, twoEach, 0)
	opened, refused := 0, 0
	for seed := range uint64(150) {
		sim, err := vfs.NewSimulator(vfs.Config{Seed: seed, DataLoss: vfs.Tear, NamespaceLoss: vfs.Keep})
		if err != nil {
			t.Fatal(err)
		}
		l, f := cutLabOn(t, sim, twoEach)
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
		rest, err := readWhole(t.Context(), sim, sealFile(f.stream, 0))
		if err != nil {
			t.Fatal(err)
		}
		before := treeOf(t, sim, "replica-v3")
		l.open()
		if bytes.HasPrefix(seal, rest) {
			opened++
			sealGoesOn(t, l, f, 2, rest)
			continue
		}
		refused++
		if len(l.rcv.SetAside()) > 0 || l.rcv.Status(f.stream).State != StateFailed || !maps.Equal(before, treeOf(t, sim, "replica-v3")) {
			t.Fatalf("seed %d: %d bytes, %+v", seed, len(rest), l.rcv.Status(f.stream))
		}
	}
	if opened < 10 || refused < 10 {
		t.Fatalf("%d opened, %d refused", opened, refused)
	}
}

// What is not surely the cut end of the last seal is refused as before, with the error of
// before, and no byte on the disk changes. The copy has four frames in two instances; the
// seal of the second one is due.
func TestCutSealRefusesOtherDamage(t *testing.T) {
	first, second := sealOf(t, twoEach, 0), sealOf(t, twoEach, 1)
	const size = 60
	cut := func(t *testing.T, l *lab, f *foreign) { put(t, l.sim, sealFile(f.stream, 1), second[:size], true) }
	gone := func(t *testing.T, l *lab, name string) {
		if err := l.sim.Unlink(t.Context(), name); err != nil {
			t.Fatal(err)
		}
	}
	wrong := func(b []byte, at int) []byte { b = bytes.Clone(b); b[at] ^= 1; return b }
	for name, c := range map[string]struct {
		damage func(t *testing.T, l *lab, f *foreign)
		reason string // of the refusal to set it aside, if the seal looks cut
	}{
		"whole length, one wrong byte": {func(t *testing.T, l *lab, f *foreign) { put(t, l.sim, sealFile(f.stream, 1), wrong(second, 70), true) }, ""},
		"whole length, zeros at the end": {func(t *testing.T, l *lab, f *foreign) {
			put(t, l.sim, sealFile(f.stream, 1), append(bytes.Clone(second[:size]), make([]byte, 20)...), true)
		}, ""},
		"one byte too many": {func(t *testing.T, l *lab, f *foreign) {
			put(t, l.sim, sealFile(f.stream, 1), append(bytes.Clone(second), 0), true)
		}, ""},
		"a wrong byte in what is there": {func(t *testing.T, l *lab, f *foreign) {
			put(t, l.sim, sealFile(f.stream, 1), wrong(second, 55)[:size], true)
		}, "not the beginning"},
		"zeros in what is there": {func(t *testing.T, l *lab, f *foreign) { put(t, l.sim, sealFile(f.stream, 1), make([]byte, 5), true) }, "not the beginning"},
		"of another instance":    {func(t *testing.T, l *lab, f *foreign) { put(t, l.sim, sealFile(f.stream, 1), first[:size], true) }, "not the beginning"},
		"with a wrong number":    {func(t *testing.T, l *lab, f *foreign) { put(t, l.sim, sealFile(f.stream, 2), second[:5], true) }, "not the seal of the last instance"},
		"a frame behind it": {func(t *testing.T, l *lab, f *foreign) {
			cut(t, l, f)
			put(t, l.sim, copyFile(f.stream, 5), f.frames[4], true)
		}, "an instance is full and has no seal before the next frame"}, // once "segment limit": a seal that is gone is damage, not a limit (REVIEW-cl5-9.md, W1)
		"a cut frame behind it": {func(t *testing.T, l *lab, f *foreign) {
			cut(t, l, f)
			put(t, l.sim, copyFile(f.stream, 5), f.frames[4][:100], true)
		}, "corruption"},
		"of the instance before, too": {func(t *testing.T, l *lab, f *foreign) {
			cut(t, l, f)
			put(t, l.sim, sealFile(f.stream, 0), first[:size], true)
		}, "corruption"},
		"the seal before it is missing": {func(t *testing.T, l *lab, f *foreign) { cut(t, l, f); gone(t, l, sealFile(f.stream, 0)) }, "not the seal of the last instance"},
		"a frame of it is missing":      {func(t *testing.T, l *lab, f *foreign) { cut(t, l, f); gone(t, l, copyFile(f.stream, 3)) }, "gap"},
		"its last frame is missing":     {func(t *testing.T, l *lab, f *foreign) { cut(t, l, f); gone(t, l, copyFile(f.stream, 4)) }, "still has room"},
		"all its frames are missing": {func(t *testing.T, l *lab, f *foreign) {
			put(t, l.sim, sealFile(f.stream, 1), second[:4], true)
			gone(t, l, copyFile(f.stream, 3))
			gone(t, l, copyFile(f.stream, 4))
		}, "still has room"},
		"a wrong byte in its last frame": {func(t *testing.T, l *lab, f *foreign) {
			cut(t, l, f)
			put(t, l.sim, copyFile(f.stream, 4), wrong(f.frames[3], 180), true)
		}, "CRC32C"},
		"another last frame": {func(t *testing.T, l *lab, f *foreign) {
			cut(t, l, f)
			put(t, l.sim, copyFile(f.stream, 4), swapped(f, 4), true)
		}, "not the beginning"},
		"another frame in the instance before": {func(t *testing.T, l *lab, f *foreign) {
			cut(t, l, f)
			put(t, l.sim, copyFile(f.stream, 2), swapped(f, 2), true)
		}, "digest"},
		"another frame than confirmed": {func(t *testing.T, l *lab, f *foreign) {
			l.flush()
			put(t, l.sim, sealFile(f.stream, 1), second[:20], true)
			put(t, l.sim, copyFile(f.stream, 4), swapped(f, 4), true)
		}, "not the one that this node confirmed"},
		"this node confirmed frames behind it": {func(t *testing.T, l *lab, f *foreign) {
			l.ingest(f.frames[4])
			l.flush()
			gone(t, l, copyFile(f.stream, 5))
			cut(t, l, f)
		}, "this node confirmed frames behind it"},
	} {
		t.Run(name, func(t *testing.T) {
			roomy := twoEach
			roomy.Instance.Bytes = 64 << 20 // room for any frame, so the number of frames decides
			l, f := cutLab(t, 4, roomy)
			c.damage(t, l, f)
			before := treeOf(t, l.sim, "replica-v3")
			_, today := segment.OpenRollingOriginSource(t.Context(), l.rcv.copies, f.stream, roomy)
			if today == nil {
				t.Fatal("the plain open takes it")
			}
			l.open()
			l.refusedAsToday(f, today, before)
			why := strings.TrimPrefix(l.rcv.streams[f.stream].err.Error(), today.Error())
			t.Logf("%q", why)
			if (why == "") != (c.reason == "") || !strings.Contains(why, c.reason) {
				t.Fatalf("the reason is %q, not %q", why, c.reason)
			}
		})
	}
}

// The seal stays while this node cannot know what it confirmed, and while its place in the
// evidence is taken.
func TestCutSealStaysWithoutItsEvidence(t *testing.T) {
	ctx, rest := t.Context(), sealOf(t, twoEach, 1)[:30]
	l, f := cutLab(t, 4, twoEach)
	put(t, l.sim, sealFile(f.stream, 1), rest, true)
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

	dir := strings.Replace(replicaDirectory(f.stream), "replica-v3/", "replica-v3/torn-evidence/", 1)
	mkdirs(t, l.sim, dir)
	put(t, l.sim, fmt.Sprintf("%s/x%020d.%x.partial", dir, 1, sha256.Sum256(rest)), []byte("something else"), true)
	before = treeOf(t, l.sim, "replica-v3")
	l.open()
	l.refusedAsToday(f, today, before)
}

// A copy that begins at an anchor: the cut seal is that of its first instance.
func TestCutSealOfATrimmedCopy(t *testing.T) {
	three := segment.OriginLimits{Instance: segment.Limits{Segments: 3, Bytes: 64 << 10}, Instances: 8}
	l, f := cutLab(t, 9, three)
	l.flush()
	basis := record.NormalRef{Stream: streamOf(id(77)), Sequence: 3, Creator: launchOf(id(77)), Kind: record.NormalSourceReleaseKind, SHA256: sha256.Sum256([]byte("release"))}
	anchor, err := segment.EncodeOriginAnchor(segment.OriginAnchor{Index: 2, First: 7, PreviousSeal: sha256.Sum256(sealOf(t, three, 1)), LastHash: sha256.Sum256(f.frames[5]), Basis: segment.AnchorRelease, Ref: basis, Checkpoint: sha256.Sum256([]byte("checkpoint"))})
	if err != nil {
		t.Fatal(err)
	}
	put(t, l.sim, replicaDirectory(f.stream)+"/"+segment.OriginAnchorName(2), anchor, true)
	for _, name := range []string{copyFile(f.stream, 1), copyFile(f.stream, 2), copyFile(f.stream, 3), copyFile(f.stream, 4), copyFile(f.stream, 5), copyFile(f.stream, 6), sealFile(f.stream, 0), sealFile(f.stream, 1)} {
		if err := l.sim.Unlink(t.Context(), name); err != nil {
			t.Fatal(err)
		}
	}
	seal := sealOf(t, three, 2)
	put(t, l.sim, sealFile(f.stream, 2), seal[:44], true)
	l.self.Incarnation = id(61)
	l.open()
	if st := l.rcv.Status(f.stream); st.State != StateOK || st.Through != 9 || len(l.rcv.SetAside()) != 1 {
		t.Fatalf("%+v, %v", st, l.rcv.streams[f.stream].err)
	}
	if rep := l.ingest(f.frames[9]); rep.Action != Appended || rep.Through != 10 {
		t.Fatalf("%+v", rep)
	}
	if got, err := readWhole(t.Context(), l.sim, sealFile(f.stream, 2)); err != nil || !bytes.Equal(got, seal) {
		t.Fatalf("the seal again: %d bytes, %v", len(got), err)
	}
}

// What a start set aside, each later one names, so a kill before its report hides nothing
// (W6 of the review of U1). Another copy's evidence is not counted for this one.
func TestKeptAsideIsNamedAtEachStart(t *testing.T) {
	l, f := cutLab(t, 2, segment.OriginLimits{})
	g := newForeign(t, origins[1])
	l.ingest(g.next())
	if n := len(l.rcv.KeptAside()); n != 0 {
		t.Fatalf("%d without any", n)
	}
	want := KeptAside{Stream: f.stream, Directory: strings.Replace(replicaDirectory(f.stream), "replica-v3/", "replica-v3/torn-evidence/", 1), Files: 1}
	put(t, l.sim, copyFile(f.stream, 3), f.frames[2][:150], true)
	if l.open(); len(l.rcv.SetAside()) != 1 || len(l.rcv.KeptAside()) != 0 {
		t.Fatalf("the first: %+v, kept %+v", l.rcv.SetAside(), l.rcv.KeptAside())
	}
	for range 2 {
		l.sim.Crash()
		if l.open(); len(l.rcv.SetAside()) != 0 || len(l.rcv.KeptAside()) != 1 || l.rcv.KeptAside()[0] != want {
			t.Fatalf("a later one: kept %+v", l.rcv.KeptAside())
		}
	}
	put(t, l.sim, copyFile(f.stream, 3), f.frames[2][:90], true)
	if l.open(); len(l.rcv.SetAside()) != 1 || len(l.rcv.KeptAside()) != 1 || l.rcv.KeptAside()[0] != want {
		t.Fatalf("a second cut: kept %+v", l.rcv.KeptAside())
	}
}

// What was set aside of a seal names the frame behind it, as long as the copy has not got that one. Once the copy was begun anew its
// instances count from 0 again, and only a seal that says its last frame says anything. A file with other bytes is an error.
func TestCutSealAsideIsAWordOfTheNextFrame(t *testing.T) {
	seal := sealOf(t, twoEach, 0)
	for _, x := range []struct {
		size      int
		came, new bool
		want      uint64
	}{{size: 20, want: 3}, {size: 70, want: 3}, {size: 20, came: true}, {size: 70, came: true}, {size: 20, new: true}, {size: 70, new: true, want: 3}} {
		l, f := cutLab(t, 2, twoEach)
		put(t, l.sim, sealFile(f.stream, 0), seal[:x.size], false)
		l.open()
		if x.came {
			l.ingest(f.frames[2])
		}
		if x.new {
			mkdirs(t, l.sim, evidenceRoot+"/"+streamSuffix(f.stream))
		}
		copied := func(s record.OriginStream) *segment.OriginSource {
			src, err := l.rcv.Copy(s)
			if err != nil {
				t.Fatal(err)
			}
			return src
		}
		got, err := BegunAside(t.Context(), l.sim, authority(), selfNode, copied)
		if err != nil || len(got) != min(1, int(x.want)) || len(got) == 1 && got[0] != (record.BegunFrame{Stream: f.stream, Sequence: x.want}) {
			t.Errorf("%+v: %+v %v", x, got, err)
		}
		if err := l.sim.Unlink(t.Context(), l.rcv.SetAside()[0].Path); err != nil {
			t.Fatal(err)
		}
		put(t, l.sim, l.rcv.SetAside()[0].Path, seal[:x.size-1], true)
		if _, err := BegunAside(t.Context(), l.sim, authority(), selfNode, copied); !errors.Is(err, segment.ErrCorrupt) {
			t.Errorf("%+v: other bytes: %v", x, err)
		}
	}
}
