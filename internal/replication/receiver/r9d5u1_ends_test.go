package receiver

import (
	"crypto/sha256"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// The frame that is cut fills its instance to the last byte, would be one byte too long for
// it, or is the first of the next one. A checkpoint after the repair names what is there.
func TestR9d5U1InstanceEndsInBytes(t *testing.T) {
	_, f := cutLab(t, 3, segment.OriginLimits{})
	three := int64(len(f.frames[0]) + len(f.frames[1]) + len(f.frames[2]))
	for _, room := range []int64{three, three - 1, three + 1} {
		for _, whole := range []int{2, 3} {
			for _, size := range []int{0, 1, 63, 64, 128, len(f.frames[whole]) - 1} {
				limit := segment.OriginLimits{Instance: segment.Limits{Segments: 100, Bytes: room}}
				l, f := cutLab(t, whole, limit)
				rest := f.frames[whole][:size]
				put(t, l.sim, copyFile(f.stream, whole+1), rest, true)
				l.self.Incarnation = id(61)
				l.open()
				l.flush()
				if st := l.rcv.Status(f.stream); st.CheckpointThrough != uint64(whole) {
					t.Fatalf("room %d, %d whole: the checkpoint says %+v", room, whole, st)
				}
				goesOn(t, l, f, whole, rest)
			}
		}
	}
}

// Two copies are cut by the same power loss, and a third is damaged. Each is for itself.
func TestR9d5U1TwoCopiesAtOnce(t *testing.T) {
	l := newLab(t, segment.OriginLimits{})
	var all []*foreign
	for _, o := range origins {
		f := newForeign(t, o)
		l.ingest(f.next())
		l.ingest(f.next())
		f.next()
		all = append(all, f)
	}
	put(t, l.sim, copyFile(all[0].stream, 3), all[0].frames[2][:100], true)
	put(t, l.sim, copyFile(all[1].stream, 3), all[1].frames[2][:200], true)
	put(t, l.sim, copyFile(all[2].stream, 3), make([]byte, len(all[2].frames[2])), true)
	l.open()
	if n := len(l.rcv.SetAside()); n != 2 {
		t.Fatalf("%d set aside", n)
	}
	for i, want := range []State{StateOK, StateOK, StateFailed} {
		if st := l.rcv.Status(all[i].stream); st.State != want {
			t.Errorf("copy %d: %+v", i, st)
		}
	}
	for _, f := range all[:2] {
		if rep := l.ingest(f.frames[2]); rep.Action != Appended || rep.Through != 3 {
			t.Errorf("%+v", rep)
		}
	}
}

// A copy that begins at an anchor, with its checkpoint at its end: the last frame of an
// instance is cut, or the first one after a full instance.
func TestR9d5U1TrimmedCopy(t *testing.T) {
	for _, whole := range []int{8, 9} {
		l := newLab(t, segment.OriginLimits{})
		l.copyLimit = segment.OriginLimits{Instance: segment.Limits{Segments: 3, Bytes: 64 << 10}, Instances: 8}
		l.open()
		f := newForeign(t, origins[0])
		for range whole {
			l.ingest(f.next())
		}
		l.flush()
		dir := replicaDirectory(f.stream)
		seal, err := readWhole(t.Context(), l.sim, fmt.Sprintf("%s/x%020d.seal", dir, 1))
		if err != nil {
			t.Fatal(err)
		}
		basis := record.NormalRef{Stream: streamOf(id(77)), Sequence: 3, Creator: launchOf(id(77)), Kind: record.NormalSourceReleaseKind, SHA256: sha256.Sum256([]byte("release"))}
		anchor, err := segment.EncodeOriginAnchor(segment.OriginAnchor{Index: 2, First: 7, PreviousSeal: sha256.Sum256(seal), LastHash: sha256.Sum256(f.frames[5]), Basis: segment.AnchorRelease, Ref: basis, Checkpoint: sha256.Sum256([]byte("checkpoint"))})
		if err != nil {
			t.Fatal(err)
		}
		put(t, l.sim, dir+"/"+segment.OriginAnchorName(2), anchor, true)
		for n := 1; n <= 6; n++ {
			if err := l.sim.Unlink(t.Context(), copyFile(f.stream, n)); err != nil {
				t.Fatal(err)
			}
		}
		for i := range 2 {
			if err := l.sim.Unlink(t.Context(), fmt.Sprintf("%s/x%020d.seal", dir, i)); err != nil {
				t.Fatal(err)
			}
		}
		put(t, l.sim, copyFile(f.stream, whole+1), f.next()[:150], true)
		l.self.Incarnation = id(61)
		l.open()
		if st := l.rcv.Status(f.stream); st.State != StateOK || st.Through != uint64(whole) || len(l.rcv.SetAside()) != 1 {
			t.Fatalf("%d whole: %+v, %v", whole, st, l.rcv.streams[f.stream].err)
		}
		if rep := l.ingest(f.frames[whole]); rep.Action != Appended || rep.Through != uint64(whole+1) {
			t.Fatalf("%d whole: %+v", whole, rep)
		}
		l.sim.Crash()
		l.open()
		if err := l.rcv.Holds(t.Context(), f.ref(7), f.ref(whole+1)); err != nil {
			t.Fatal(err)
		}
	}
}
