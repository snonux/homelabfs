package normalnode

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// The room of ib5's slice 2 in the catch-up service: the peers follow every
// install, and superseded anchors go under the own stream's lock.

// The service does not step here: the roles may append as soon as an authority
// is installed, so the peers must not wait for the next round.
func TestCatchUpPeersFollowAuthority(t *testing.T) {
	w := newTrimWorld(t, 370)
	n, own := w.w.nodes[roleB], w.own(roleB)
	if st := own.Reserve(); st.PeersUnknown || st.Peers != 2 || st.Full {
		t.Fatalf("in the round: %+v", st)
	}
	a := w.w.authority
	a.Admitted = append(slices.Clone(a.Admitted), id(250))
	slices.SortFunc(a.Admitted, func(x, y record.UUID) int { return slices.Compare(x[:], y[:]) })
	if err := n.r.Install(a); err != nil {
		t.Fatal(err)
	}
	if st := own.Reserve(); st.Peers != 3 {
		t.Fatalf("a node joined S: %+v", st)
	}
	broken := ReadSourceFunc(func(record.NormalAuthority) (sequencer.ReadConfig, error) {
		return sequencer.ReadConfig{}, errInjected
	})
	n.r.mu.Lock()
	n.r.source = broken
	n.r.mu.Unlock()
	a.Sequencer, a.OwnerPartner = a.OwnerPartner, a.Sequencer
	if err := n.r.Install(a); err == nil {
		t.Fatal("an install whose read source fails")
	}
	if st := own.Reserve(); !st.PeersUnknown || !st.Full {
		t.Fatalf("no authority: %+v", st)
	}
}

// lowestAfter trims s until nothing at or below n is left.
func (w *trimWorld) lowestAfter(s record.OriginStream, n uint64) {
	w.w.t.Helper()
	w.until("the next trim", func() bool {
		if p := w.pass(s); p.stop != nil {
			w.w.t.Fatal(p.stop)
		}
		_, _, lowest := w.layout(s)
		return lowest > n
	})
}

// A second trim supersedes the anchor of the first one.
func TestAnchorsCompactedUnderOwnLock(t *testing.T) {
	for _, kind := range []int{kindOwn, kindCopy} {
		w := newTrimWorld(t, uint64(371+kind))
		s := w.kind(kind)
		w.finish(s)
		_, _, first := w.layout(s)
		w.write(w.streams[s], 2*trimFrames)
		w.until("the new frames everywhere", func() bool {
			for m := range w.svc {
				if m != w.streams[s] && w.through(w.streams[s], m) < first+trimFrames {
					return false
				}
			}
			return true
		})
		w.published = nil
		w.lowestAfter(s, first)
		if anchors, _, _ := w.layout(s); anchors != 2 {
			t.Fatalf("kind %d: %d anchors after two trims", kind, anchors)
		}
		dir := segment.OriginDirectory(s)
		if kind == kindCopy {
			dir = copyDirectory(s)
		}
		steps := w.lockHeld("unlink " + dir + "/a")
		w.pass(s)
		if anchors, _, _ := w.layout(s); anchors != 1 || steps() != 1 {
			t.Fatalf("kind %d: %d anchors, %d unlinks", kind, anchors, steps())
		}
	}
}
