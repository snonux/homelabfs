package normalnode

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/verify"
)

// For O=C, M=A uses the sequencer's own serial allocator. All three
// receipts belong to that stream. Rebind the whole chain so the hashes
// and the independent tip match even after changing an early receipt.
func TestReviewBootstrapPreparedBinding(t *testing.T) {
	for _, name := range []string{"slot", "origin", "overlappingDependency", "splitSequencer"} {
		t.Run(name, func(t *testing.T) {
			_, r, in := bootstrapFixture(t, 6547)
			c := &in.Published.Claims[1]
			e := c.Evidence
			cert := reviewBootstrapRecord(t, in.Frames, e.Selected.Certificate)
			sel := cert.Payload.(record.SlotSelection)
			choice := reviewBootstrapRecord(t, in.Frames, sel.Choice)
			ch := choice.Payload.(record.OriginChoice)
			if ch.Prepared == nil || ch.Prepared.Stream != sel.Grant.Stream || ch.Prepared.Sequence <= sel.Grant.Sequence {
				t.Fatal("expected M=A after the grant")
			}
			overlay := verify.FrameMap{}
			hold := func(f record.NormalRecord) record.NormalRef {
				if _, ok := f.Payload.(record.MemoryAcceptance); ok && name == "splitSequencer" {
					f.Stream.Journal[0] ^= 1
				}
				raw, ref := reviewBootstrapEncode(t, f)
				overlay[ref] = raw
				return ref
			}
			prep := reviewBootstrapRecord(t, in.Frames, *ch.Prepared)
			changePreparedBinding(t, name, &prep, *ch.Prepared)
			*ch.Prepared = hold(prep)
			choice.Payload = ch
			sel.Choice = hold(choice)
			bindOverlap(t, in.Frames, hold, e, cert, sel)
			in.Published.Through = e.Selected
			base := in.Frames
			in.Frames = reviewBootstrapRead(func(ref record.NormalRef) ([]byte, bool) {
				if raw, ok := overlay[ref]; ok {
					return raw, true
				}
				return base.Frame(ref)
			})
			if err := c.CheckResolved(); err != nil {
				t.Fatal(err)
			}
			rejectBootstrap(t, r, in)
		})
	}
}

func changePreparedBinding(t *testing.T, name string, prep *record.NormalRecord, old record.NormalRef) {
	t.Helper()
	a := prep.Payload.(record.MemoryAcceptance)
	switch name {
	case "slot":
		a.Slot.Serial--
	case "origin":
		a.Origin.Journal[0] ^= 1
	case "overlappingDependency":
		// The receipt now requires two different frames at its own position.
		// Both are available from the exact-reference store.
		a.Dependencies = []record.NormalRef{a.Grant, old}
	case "splitSequencer":
		// Reset the recipient to the grant position in a second journal.
		prep.Sequence = a.Grant.Sequence
	default:
		t.Fatal(name)
	}
	prep.Payload = a
}
