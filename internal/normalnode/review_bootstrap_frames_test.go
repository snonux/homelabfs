package normalnode

import (
	"context"
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/verify"
	"git.buetow.org/homelabfs/internal/storage"
)

type reviewBootstrapRead func(record.NormalRef) ([]byte, bool)

func (read reviewBootstrapRead) Frame(ref record.NormalRef) ([]byte, bool) { return read(ref) }

func reviewBootstrapRecord(t *testing.T, frames verify.Frames, ref record.NormalRef) record.NormalRecord {
	t.Helper()
	raw, ok := frames.Frame(ref)
	if !ok {
		t.Fatal("missing fixture frame", ref.Kind)
	}
	r, err := record.DecodeNormal(raw)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func reviewBootstrapEncode(t *testing.T, r record.NormalRecord) ([]byte, record.NormalRef) {
	t.Helper()
	raw, err := record.EncodeNormal(r)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := record.NormalReference(raw)
	if err != nil {
		t.Fatal(err)
	}
	return raw, ref
}

// Keep the redo identical and change only the grant's baseline after the
// proof check. Matching the recomputed stage cannot catch this substitution.
func TestReviewBootstrapGrantChangesAtRedo(t *testing.T) {
	_, r, in := bootstrapFixture(t, 6544)
	c := in.Published.Claims[1]
	sel := reviewBootstrapRecord(t, in.Frames, c.Evidence.Selected.Certificate)
	ref := sel.Payload.(record.SlotSelection).Grant
	rec := reviewBootstrapRecord(t, in.Frames, ref)
	g := rec.Payload.(record.NormalGrant)
	g.Baseline[7] ^= 1
	rec.Payload = g
	changed, _ := reviewBootstrapEncode(t, rec)

	// PREPARED_ACCEPT can itself depend on the grant. Count the reads
	// made by the verifier so all of them get the original bytes.
	frames := in.Frames
	reads, allowed := 0, 0
	in.Frames = reviewBootstrapRead(func(id record.NormalRef) ([]byte, bool) {
		if id == ref {
			reads++
			if allowed > 0 && reads > allowed {
				return changed, true
			}
		}
		return frames.Frame(id)
	})
	v, err := verify.New(verify.Config{Authority: in.View.Authority, Trusted: c.Stage.Previous, Frames: in.Frames})
	if err != nil {
		t.Fatal(err)
	}
	check := logicalview.Check{Authority: in.View.Authority, Phase: logicalview.Publication, Stage: c.Stage, Evidence: *c.Evidence}
	if err := v.Check(t.Context(), check); err != nil {
		t.Fatal(err)
	}
	allowed, reads = reads, 0
	rejectBootstrap(t, r, in)
	if allowed == 0 || reads <= allowed {
		t.Fatal("did not reach the altered redo grant")
	}
}

// Make a second, self-consistent result and receipt under the real
// certificate. Only the original grant fixes the exact returned data.
func TestReviewBootstrapResultDisagreesWithGrant(t *testing.T) {
	_, r, in := bootstrapFixture(t, 6545)
	e := in.Published.Claims[1].Evidence
	res, err := record.DecodeNormal(e.Result)
	if err != nil {
		t.Fatal(err)
	}
	result := res.Payload.(record.NormalResult)
	result.Value.Data = append(slices.Clone(result.Value.Data), 1)
	res.Payload = result
	e.Result, e.Sources[0].Last = reviewBootstrapEncode(t, res)
	receipt := reviewBootstrapRecord(t, in.Frames, e.Acceptances[1])
	a := receipt.Payload.(record.MemoryAcceptance)
	a.Target = e.Sources[0].Last
	a.Dependencies = []record.NormalRef{a.Target}
	receipt.Payload = a
	raw, ref := reviewBootstrapEncode(t, receipt)
	e.Acceptances[1] = ref
	frames := in.Frames
	readGrant := false
	in.Frames = reviewBootstrapRead(func(id record.NormalRef) ([]byte, bool) {
		switch id {
		case ref:
			return raw, true
		case a.Target:
			return e.Result, true
		case result.Grant:
			readGrant = true
		}
		return frames.Frame(id)
	})
	rejectBootstrap(t, r, in)
	if !readGrant {
		t.Fatal("never checked the grant fixing the result")
	}
}

// Look directly at each callback's image. Slot five needs slot four's
// create, while neither callback should see its own create yet.
func TestReviewBootstrapPredecessorAtEachSlot(t *testing.T) {
	_, r, in := bootstrapFixture(t, 6546)
	n := 0
	check := func(_ context.Context, before storage.Image, c logicalview.Claim) error {
		op := c.Stage.Operations[0]
		if op.Position.Sequence != before.Position.Sequence+1 || c.Stage.Claim != in.Published.Claims[n].Stage.Claim {
			t.Fatal("wrong prior position or slot")
		}
		for i, name := range []string{"after1", "after2"} {
			found := slices.ContainsFunc(before.Entries, func(e storage.Entry) bool { return e.Name == name && e.Target != nil })
			if found != (i < n) {
				t.Fatalf("slot %d sees %q = %t", c.Stage.Slot.Serial, name, found)
			}
		}
		c.Evidence.Result[0] ^= 1
		c.Stage.Operations[0].Objects[0].After.Attr.Mode ^= 1
		n++
		if n == 2 {
			return context.Canceled
		}
		return nil
	}
	in.CheckPublished = func(record.ClosureCheckpoint, logicalview.RetiredClaims) (logicalview.CheckPublication, error) {
		return check, nil
	}
	start := in.View.Budget.Usage()
	s, _, err := r.RestoreInstalled(t.Context(), in)
	if n != 2 || !errors.Is(err, context.Canceled) || s != nil || start != in.View.Budget.Usage() {
		t.Fatal("late rejection lost or private reservation leaked", n, err)
	}
	for _, c := range in.Published.Claims {
		if _, err := record.DecodeNormal(c.Evidence.Result); err != nil || c.CheckResolved() != nil {
			t.Fatal("callback edits escaped to caller", err)
		}
	}
}
