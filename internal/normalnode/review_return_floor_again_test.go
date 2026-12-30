package normalnode

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery"
)

// Review of 9d5: several returns on a volume that goes on, with a checkpoint between them.

// reviewAbove is what C's launch reads from a disk with the whole journal at a floor.
func reviewAbove(t *testing.T, whole []recovery.Frame, floor *record.ReportFloor) recovery.Scan {
	t.Helper()
	last := whole[len(whole)-1].Ref
	s := recovery.Scan{Stream: last.Stream, Floor: floor, Frames: slices.Clone(whole[floor.At():])}
	s.Inspection.VerifiedThrough, s.Inspection.Last = uint64(len(whole)), &last
	for _, f := range whole[:floor.At()] {
		s.Below = append(s.Below, sha256.Sum256(f.Raw))
	}
	if floor != nil && (whole[floor.At()-1].Ref != floor.Last || recovery.PrefixDigest(s.Below) != floor.Prefix) {
		t.Fatal("C's whole journal does not fit A's floor")
	}
	return s
}

// reviewNextAbove is the return of the launch after o's, whose disk has whole. It fails if C
// itself would not give A one report.
func (o *openSeal) reviewNextAbove(whole []recovery.Frame, n byte) (*openSeal, error) {
	t := o.c.t
	t.Helper()
	old, next := o.x.successor, record.Launch{Node: o.x.old.Node, Incarnation: record.UUID{n}}
	att := segment.ExclusionAttestation{Cluster: o.c.authority.Cluster, Old: old, Successor: next, Boot: record.UUID{n, 1},
		LocalCache: segment.CacheBootChanged, Clients: segment.ClientsNone, Revocations: []record.Launch{o.c.authority.Sequencer}}
	raw, err := segment.EncodeExclusionAttestation(att)
	digest, derr := segment.ExclusionAttestationHash(att)
	sessions := RestartSessions{Node: o.c.hosts[roleA]}
	desc, serr := sessions.Advertise()
	if err := errors.Join(err, derr, serr); err != nil {
		t.Fatal(err)
	}
	if err := sessions.Negotiate(cluster.Identity{Node: next.Node, Incarnation: next.Incarnation, Cluster: o.c.authority.Cluster}, id(199), desc); err != nil {
		t.Fatal(err)
	}
	floor, err := sessions.ReturnFloor(next)
	if err != nil {
		t.Fatal(err)
	}
	scan := reviewAbove(t, whole, floor)
	order := map[record.Launch]int{}
	for _, f := range whole {
		if order[f.Ref.Creator] == 0 {
			order[f.Ref.Creator] = len(order) + 1
		}
	}
	if err := (orderedLocalDisk{order: order}).checkAuthors(scan); err != nil {
		return nil, fmt.Errorf("C refuses its own journal: %w", err)
	}
	if !recovery.ReturnedInOrder(scan.Frames, order) {
		return nil, errors.New("C finds its launches out of order")
	}
	s := recovery.Submission{Old: old, Successor: next, Attempt: record.UUID{n, 2}, Attestation: raw, Exclusion: digest}
	s.Reports, err = recovery.BuildReports(scan, recovery.ReportInput{Authority: o.ticket.prior.hash, Previous: old, Successor: next, Attempt: s.Attempt, Exclusion: digest})
	if err != nil {
		return nil, err
	}
	if len(s.Reports) != 1 {
		return nil, fmt.Errorf("C makes %d reports, and A takes one", len(s.Reports))
	}
	out := &openSeal{c: o.c, a: o.a, s: s, tail: recovery.LastFrames(scan.Frames)}
	out.x = serialExclusion{authority: o.c.authority, old: old, successor: next, attempt: s.Attempt, exclusion: digest, continuous: true}
	out.ticket = &RestartSeal{sessions: sessions, prior: o.c.nodes[roleA].r.exclusion(next.Node), report: s.Reports[0].Ref, attestation: raw, exclusion: &out.x, proposal: s.Reports[0].Raw}
	return out, nil
}

// reviewCopied gives A's receiver whole, as C's catch-up does once it is back, and then runs
// one pass of the producer.
func (w *retireMount) reviewCopied(whole []recovery.Frame) error {
	t := w.retireWorld.t
	t.Helper()
	for _, f := range whole {
		if _, err := w.copies.rcv.Ingest(t.Context(), w.nodes[roleC].launch.Node, f.Raw); err != nil {
			t.Fatalf("A's copy refuses frame %d: %v", f.Ref.Sequence, err)
		}
	}
	w.p = func() *checkpointer { stopProducer(t, w.p); return w.producerAt(roleA, w.disk, 1) }()
	return errors.Join(w.closureOfA().releasePublished(), w.p.pass(t.Context()))
}

func (w *retireMount) reviewWhole() (whole []recovery.Frame) {
	for _, raw := range w.copies.journal(roleC) {
		whole = append(whole, frameOf(w.retireWorld.t, raw))
	}
	return whole
}

// C stops at each message of a write or a sync, and comes back. A checkpoint then covers all of
// that, so the floor is at the very slot that the return ended, and C stops again before any
// other change. A healthy C comes back each time.
func TestReviewReturnsAgainRightBehindTheFloor(t *testing.T) {
	for _, sync := range []bool{false, true} {
		for k := range int64(14) {
			for _, n := range []int{9, 11} { // with one slot, or some, behind the first floor
				what := fmt.Sprintf("sync %v, message %d, %d changes", sync, k+1, n)
				w, f := newReturnMount(t, 90700+uint64(k), n)
				q := fsapi.Command{Operation: fsapi.Write, Object: f, Data: []byte("open")}
				if sync {
					q = fsapi.Command{Operation: fsapi.Sync, Object: f, Durability: fsapi.FileDurability}
				}
				w.stopsAt(k+1, q, true)
				o := w.returns(nil)
				whole := w.reviewWhole()
				if !o.seal(o.tail) {
					t.Fatalf("%s: no first seal", what)
				}
				scan, kind := reviewComplete(t, o, recovery.Scan{Frames: whole})
				whole = scan.Frames
				for r := range 3 {
					before := w.floor()
					if err := w.reviewCopied(whole); err != nil {
						t.Errorf("%s, %s: the pass before return %d: %v", what, kind, r+2, err)
						break
					}
					moved := w.floor() != before
					next, err := o.reviewNextAbove(whole, 0x71+byte(r))
					if err != nil {
						t.Errorf("%s, %s: return %d (floor moved: %v): %v", what, kind, r+2, moved, err)
						break
					}
					if o = next; !o.seal(o.tail) {
						t.Errorf("%s, %s: return %d (floor moved: %v): A refuses a healthy C", what, kind, r+2, moved)
						break
					}
					scan, _ = reviewComplete(t, o, recovery.Scan{Frames: whole})
					whole = scan.Frames
				}
			}
		}
	}
}
