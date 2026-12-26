package normalnode

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/verify"
)

// The individual frames and every link are valid. One position in the
// last slot overlaps a previous phase. No store can hold both frames.
func TestBootstrapEarlyOverlap(t *testing.T) {
	for _, name := range []string{"fragment", "prepared"} {
		t.Run(name, func(t *testing.T) {
			_, r, in := bootstrapFixture(t, 6489)
			c := &in.Published.Claims[1]
			e := c.Evidence
			overlay := verify.FrameMap{}
			hold := func(f record.NormalRecord) record.NormalRef {
				raw, ref := reviewBootstrapEncode(t, f)
				overlay[ref] = raw
				return ref
			}
			cert := reviewBootstrapRecord(t, in.Frames, e.Selected.Certificate)
			sel := cert.Payload.(record.SlotSelection)
			choice := reviewBootstrapRecord(t, in.Frames, sel.Choice)
			ch := choice.Payload.(record.OriginChoice)
			if name == "fragment" {
				part := reviewBootstrapRecord(t, in.Frames, ch.Fragment[0])
				part.Sequence = in.Published.Claims[0].Evidence.Sources[0].Last.Sequence
				ch.Fragment[0] = hold(part)
			} else {
				prep := reviewBootstrapRecord(t, in.Frames, *ch.Prepared)
				prep.Sequence = sel.Grant.Sequence
				*ch.Prepared = hold(prep)
			}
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

// Rebuild every following reference, including each receipt dependency.
func bindOverlap(t *testing.T, frames verify.Frames, hold func(record.NormalRecord) record.NormalRef, e *logicalview.Evidence, cert record.NormalRecord, sel record.SlotSelection) {
	t.Helper()
	replace := func(i int, target record.NormalRef) record.NormalRef {
		f := reviewBootstrapRecord(t, frames, e.Acceptances[i])
		a := f.Payload.(record.MemoryAcceptance)
		a.Target = target
		a.Dependencies = []record.NormalRef{target}
		f.Payload = a
		e.Acceptances[i] = hold(f)
		return e.Acceptances[i]
	}
	sel.Acceptance = replace(0, sel.Choice)
	cert.Payload = sel
	e.Proof, e.Selected.Certificate = reviewBootstrapEncode(t, cert)
	hold(cert)
	res, err := record.DecodeNormal(e.Result)
	if err != nil {
		t.Fatal(err)
	}
	result := res.Payload.(record.NormalResult)
	result.Selected = e.Selected
	res.Payload = result
	e.Result, e.Sources[0].Last = reviewBootstrapEncode(t, res)
	hold(res)
	replace(1, e.Sources[0].Last)
}
