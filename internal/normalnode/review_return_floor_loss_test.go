package normalnode

import (
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

// Review of 9d5: C comes back from a disk that lost its end, or that has another frame somewhere
// above the floor.

// reviewKnows is the highest frame of C's stream that A knows to have been on C's disk: by C's
// DURABLE, by its own copy, or by a frame that C sends only once it is synced.
func (w *retireMount) reviewKnows(stream record.OriginStream) (n uint64) {
	t, cl := w.retireWorld.t, w.closureOfA()
	t.Helper()
	if s, ok := cl.stated.last(stream); ok {
		n = s.Sequence
	}
	last, err := cl.copies.end(t.Context(), stream)
	if err != nil {
		t.Fatal(err)
	}
	if last != nil {
		n = max(n, last.Sequence)
	}
	for _, ref := range cl.frames.Refs() {
		if ref.Stream == stream && ref.Kind != record.NormalFragmentKind {
			n = max(n, ref.Sequence)
		}
	}
	return n
}

// reviewFrom is o with a report about whole instead, or nil if C itself stops.
func (o *openSeal) reviewFrom(t *testing.T, whole []recovery.Frame) *openSeal {
	t.Helper()
	b := o.a.floor.base
	if uint64(len(whole)) <= b.Floor.Through {
		return nil // ScanStreamAbove refuses it
	}
	return o.reviewRebuild(reviewAbove(t, whole, &b.Floor))
}

// reviewRebuild is rebuild for a scan above a floor.
func (o *openSeal) reviewRebuild(scan recovery.Scan) *openSeal {
	reports, err := recovery.BuildReports(scan, recovery.ReportInput{Authority: o.ticket.prior.hash, Previous: o.x.old, Successor: o.s.Successor, Attempt: o.s.Attempt, Exclusion: o.s.Exclusion})
	if err != nil || len(reports) != 1 {
		return nil
	}
	out := *o
	out.s.Reports, out.tail = reports, recovery.LastFrames(scan.Frames)
	ticket := *o.ticket
	ticket.exclusion, ticket.report, ticket.proposal = &out.x, reports[0].Ref, reports[0].Raw
	out.ticket = &ticket
	return &out
}

// Of every end that C's disk can have, down to the floor, A takes only one that has all that A
// knows C to have had, and of those with a changed frame none.
func TestReviewReturnAboveAFloorFromALossyDisk(t *testing.T) {
	refused, taken := 0, 0
	for k := range int64(14) {
		for _, sync := range []bool{false, true} {
			for _, copied := range []bool{false, true} {
				what := fmt.Sprintf("message %d, sync %v, copied %v", k+1, sync, copied)
				w, f := newReturnMount(t, 90800+uint64(k), 10)
				q := fsapi.Command{Operation: fsapi.Write, Object: f, Data: []byte("open")}
				if sync {
					q = fsapi.Command{Operation: fsapi.Sync, Object: f, Durability: fsapi.FileDurability}
				}
				w.stopsAt(k+1, q, copied)
				o := w.returns(nil)
				whole := w.reviewWhole()
				knows, floor := w.reviewKnows(whole[0].Ref.Stream), w.floor().Floor.Through
				for i := int(floor); i < len(whole); i++ { // another frame at one place
					if whole[i].Ref.Kind == record.NormalBarrierKind {
						continue // A only counts syncs, see retainedReport
					}
					r := whole[i].Record
					r.Observed.Seconds++
					raw, err := record.EncodeNormal(r)
					if err != nil {
						t.Fatal(err)
					}
					changed := append(append(whole[:i:i], frameOf(t, raw)), whole[i+1:]...)
					if d := o.reviewFrom(t, changed); d != nil && uint64(i) < knows && d.seal(d.tail) {
						t.Fatalf("%s: A takes another frame %d, and knows C's disk up to %d", what, i+1, knows)
					}
				}
				for n := int(floor); n <= len(whole); n++ { // the end is lost
					d := o.reviewFrom(t, whole[:n])
					if d == nil || !d.seal(d.tail) {
						refused++
						if n == len(whole) {
							t.Errorf("%s: A refuses the whole disk", what)
						}
						continue
					}
					taken++
					if uint64(n) < knows {
						t.Errorf("%s: A takes a disk with %d frames, and knows of %d; the floor is at %d", what, n, knows, floor)
					}
					break // A has its seal now
				}
			}
		}
	}
	t.Logf("%d refused, %d taken", refused, taken)
}

// The same right behind a return, with the floor where the first return's end left it, or moved
// by a pass to the very slot that the return ended.
func TestReviewReturnAgainAboveAFloorFromALossyDisk(t *testing.T) {
	for _, moves := range []bool{false, true} {
		for k := range int64(10) {
			what := fmt.Sprintf("message %d, the floor moves %v", k+1, moves)
			w, f := newReturnMount(t, 90850+uint64(k), 10)
			w.stopsAt(k+1, fsapi.Command{Operation: fsapi.Write, Object: f, Data: []byte("open")}, true)
			o := w.returns(nil)
			whole := w.reviewWhole()
			if !o.seal(o.tail) {
				t.Fatalf("%s: no first seal", what)
			}
			scan, _ := reviewComplete(t, o, recovery.Scan{Frames: whole})
			whole = scan.Frames
			if moves {
				if err := w.reviewCopied(whole); err != nil {
					t.Fatal(err)
				}
			}
			next, err := o.reviewNextAbove(whole, 0x71)
			if err != nil {
				t.Errorf("%s: C stays out: %v", what, err)
				continue
			}
			for n := int(w.floor().Floor.Through); n < len(whole); n++ {
				if d := next.reviewFrom(t, whole[:n]); d != nil && d.seal(d.tail) {
					t.Fatalf("%s: A takes %d frames of %d, all of which it took itself", what, n, len(whole))
				}
			}
		}
	}
}
