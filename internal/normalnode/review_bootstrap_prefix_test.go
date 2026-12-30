package normalnode

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/verify"
	"git.buetow.org/homelabfs/internal/storage"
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

// Keep the real first COMMIT. The second choice instead declines and
// protects the grant's no-effect result. No prepared receipt is available.
func TestReviewBootstrapCommitThenDecline(t *testing.T) {
	_, r, in := bootstrapFixture(t, 6548)
	last := in.Published.Claims[1].Evidence
	in.Frames = reviewDeclinedFrames(t, in.Frames, last)
	in.Published.Through = last.Selected
	checked := 0
	in.CheckPublished = func(m record.ClosureCheckpoint, retired logicalview.RetiredClaims) (logicalview.CheckPublication, error) {
		check, err := fsservice.CheckReplicaPublications(m, retired, in.View.Authority, in.Frames)
		if err != nil {
			return nil, err
		}
		return func(ctx context.Context, before storage.Image, c logicalview.Claim) error {
			if err := check(ctx, before, c); err != nil {
				return err
			}
			checked++
			if c.Evidence.NoEffect {
				return context.Canceled // discard the private reconstruction after both checks
			}
			return nil
		}, nil
	}
	s, _, err := r.RestoreInstalled(t.Context(), in)
	if checked != 2 || !errors.Is(err, context.Canceled) || s != nil {
		t.Fatal("wanted a verified COMMIT and DECLINE", checked, err)
	}
}

func reviewDeclinedFrames(t *testing.T, base verify.Frames, e *logicalview.Evidence) verify.Frames {
	t.Helper()
	overlay := verify.FrameMap{}
	hold := func(f record.NormalRecord) record.NormalRef {
		raw, ref := reviewBootstrapEncode(t, f)
		overlay[ref] = raw
		return ref
	}
	cert := reviewBootstrapRecord(t, base, e.Selected.Certificate)
	sel := cert.Payload.(record.SlotSelection)
	grant := reviewBootstrapRecord(t, base, sel.Grant).Payload.(record.NormalGrant)
	choice := reviewBootstrapRecord(t, base, sel.Choice)
	ch := choice.Payload.(record.OriginChoice)
	dropped := *ch.Prepared
	ch.Prepared, ch.Choice = nil, 2
	choice.Payload = ch
	sel.Choice, sel.Outcome = hold(choice), 2
	result, err := record.DecodeNormal(e.Result)
	if err != nil {
		t.Fatal(err)
	}
	value := result.Payload.(record.NormalResult)
	value.Value = grant.NoEffectResult
	result.Payload = value
	e.NoEffect = true
	e.Result, _ = reviewBootstrapEncode(t, result)
	bindOverlap(t, base, hold, e, cert, sel)
	return reviewBootstrapRead(func(ref record.NormalRef) ([]byte, bool) {
		if ref == dropped {
			return nil, false
		}
		if raw, ok := overlay[ref]; ok {
			return raw, true
		}
		return base.Frame(ref)
	})
}
