package normalnode

import (
	"fmt"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// addEarlier gives B n more journals of earlier lifetimes with one frame each,
// before its next relaunch.
func (w *trimWorld) addEarlier(n int) {
	t := w.w.t
	t.Helper()
	for i := range n {
		s := w.earlier
		s.Journal = record.UUID{0: 1, 6: 0x40, 8: 0x80, 15: byte(i + 1)}
		if err := makeOriginDirectory(t.Context(), w.disks[roleB], s); err != nil {
			t.Fatal(err)
		}
		src, err := segment.OpenRollingOriginSource(t.Context(), w.disks[roleB], s, trimLimits)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := src.Append(t.Context(), ownFrame(t, s, 1)); err != nil {
			t.Fatal(err)
		}
		w.streams[s] = roleB
	}
}

// The 65th restart ended all trims for good: no more than 64 earlier journals
// were opened, and nothing is trimmed while one is unknown (review of the lease
// holder, D3).
func TestTrimsGoOnAfterManyRestarts(t *testing.T) {
	w := newTrimWorld(t, 390)
	w.addEarlier(70)
	w.relaunch(true)
	svc := w.svc[roleB]
	if r := svc.current(); r == nil || r.unknown != nil || len(r.earlier) != 72 {
		t.Fatalf("the round: %+v", r)
	}
	w.until("every node's checkpoints of all of them", func() bool {
		o, ok := svc.DeliveryObservation()
		return ok && o.Converged
	})
	w.finish(w.earlier)
}

// B's own stream of an earlier lifetime holds B's checkpoints of A and C. As
// long as B's present stream has none as high, a trim keeps them. Once it has,
// they go, and what they proved is still known in the next lifetime.
func TestEarlierEvidenceMovesToTheOwnStream(t *testing.T) {
	w := newTrimWorld(t, 391)
	old, copied := w.own(roleB).Stream(), w.kind(kindCopy)
	w.write(roleB, trimFrames) // so that the checkpoints are not in the last instance
	w.until("B's frames elsewhere", func() bool { return w.through(roleB, roleA) >= 2*trimFrames && w.through(roleB, roleC) >= 2*trimFrames })
	w.relaunch(true)
	w.until("B's checkpoints in its new stream", func() bool {
		r := w.svc[roleB].current().receiver
		return r.Status(copied).CheckpointThrough >= trimFrames && r.Status(w.own(roleA).Stream()).CheckpointThrough >= trimFrames && w.own(roleB).Next() > 3
	})
	pinned := lastCheckpoint(t, w, old)
	w.finishPast(old, pinned)

	// The next lifetime has only the later evidence. It must still see a loss.
	if err := w.svc[roleB].Close(); err != nil {
		t.Fatal(err)
	}
	if err := w.disks[roleB].Simulator.Unlink(t.Context(), copyFrame(copied, trimFrames)); err != nil {
		t.Fatal(err)
	}
	w.relaunchAs(id(212), false) // a crash would bring the frame back
	if want := fmt.Sprintf("ends at %d, but this node confirmed %d", trimFrames-1, trimFrames); !w.reported(roleB, want) {
		t.Fatalf("no report %q in %q", want, w.reports[roleB])
	}
}

// lastCheckpoint is the position of the last receiver checkpoint in B's stream s.
func lastCheckpoint(t *testing.T, w *trimWorld, s record.OriginStream) (last uint64) {
	t.Helper()
	err := segment.ScanOriginSource(t.Context(), w.disks[roleB].Simulator, s, trimLimits, func(ref record.NormalRef, _ []byte) error {
		if ref.Kind == record.NormalFrontierKind {
			last = ref.Sequence
		}
		return nil
	})
	if err != nil || last == 0 {
		t.Fatalf("no checkpoint in %s: %v", s.Journal, err)
	}
	return last
}

// finishPast trims s until its first retained frame lies above n.
func (w *trimWorld) finishPast(s record.OriginStream, n uint64) {
	w.w.t.Helper()
	var p gcPass
	for deadline := time.Now().Add(gcWait); time.Now().Before(deadline); {
		if _, _, lowest := w.layout(s); lowest > n {
			return
		}
		if p = w.pass(s); p.stop != nil {
			break
		}
		w.tick()
	}
	w.w.t.Fatalf("never trimmed past %d: err %v, stop %v, blocked %v", n, p.err, p.stop, p.blocked)
}

// Only a checkpoint of the present stream that says at least as much lets one of
// an earlier stream go.
func TestSupersededCheckpoints(t *testing.T) {
	origin, other := deliveryStream(id(3)), deliveryStream(id(4))
	at := func(s record.OriginStream, sequence, durable uint64) map[record.OriginStream]ownCheckpoint {
		return map[record.OriginStream]ownCheckpoint{s: {sequence: sequence, durable: durable}}
	}
	for name, c := range map[string]struct {
		present map[record.OriginStream]ownCheckpoint
		kept    int
	}{
		"none":              {nil, 1},
		"lower":             {at(origin, 90, 6), 1},
		"equal":             {at(origin, 2, 7), 0},
		"higher":            {at(origin, 2, 8), 0},
		"of another stream": {at(other, 90, 9), 1},
	} {
		if got := withoutSuperseded(at(origin, 5, 7), c.present); len(got) != c.kept {
			t.Errorf("%s: %d kept, want %d", name, len(got), c.kept)
		}
	}
}
