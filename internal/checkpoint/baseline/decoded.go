package baseline

// Claim artifacts that a producer has decoded before (task 9d5, slice 6c4b;
// docs/spec/Checkpoints-W3-producer.md, "What a pass reads"). Each checkpoint names the
// artifacts of all claims since slot 1, and each pass reads them all. Decoding them each
// time took most of a pass.
//
// The name of an artifact is the SHA-256 of its bytes. So bytes that still have that hash
// are the bytes that were decoded, and every check that depends on them alone would end as
// it did then. What depends on something else, the cut before the first claim and the
// ledger of this baseline, is checked again each time, from facts that were kept. Bytes
// that a disk changed in between have another hash: they are refused, never decoded.

import (
	"context"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
)

// Decoded remembers claim artifacts for CheckClaims. The zero value knows none. It is not
// safe for concurrent use.
type Decoded struct {
	facts map[record.Hash]facts // by the hash of the artifact
	read  map[record.Hash]bool  // since the last Pass
}

// SlotBytes is what Decoded keeps at most for one slot, with 16 or more in an artifact
// (measured; TestDecodedBytes).
const SlotBytes = 100

// facts are what a checked artifact says about anything outside it, and whose it is.
type facts struct {
	cluster, closure record.UUID
	of               Range
	previous         *record.SelectedRef // of the first claim
	last             record.SelectedRef
	ids              []fsapi.UUID // by slot
}

// Pass begins a new pass: every artifact is read again, once, the next time it is named.
func (d *Decoded) Pass() { d.read = map[record.Hash]bool{} }

// Written says that ref was written just now: it is read again also in this pass.
func (d *Decoded) Written(ref record.ArtifactRef) { delete(d.read, ref.SHA256) }

// CheckClaims makes the checks of EachClaim. It reads an artifact once in each pass, and
// decodes it only the first time.
func (b Baseline) CheckClaims(ctx context.Context, d *Decoded) error {
	if d.read == nil {
		d.Pass()
	}
	return b.eachRange(ctx, func(r Range, at *joint) error {
		f, err := b.factsOf(ctx, r, d)
		if err != nil {
			return err
		}
		if err := follows(r.First, f.previous, at.last); err != nil {
			return err
		}
		for i, id := range f.ids {
			if err := at.known(r.First+uint64(i), id); err != nil {
				return err
			}
		}
		at.last = f.last
		return nil
	})
}

// factsOf reads the artifact of r unless this pass did, and decodes it unless d knows it
// as exactly this range.
func (b Baseline) factsOf(ctx context.Context, r Range, d *Decoded) (facts, error) {
	name := r.Artifact.SHA256
	f, ok := d.facts[name]
	ok = ok && f.of == r && f.cluster == b.Cluster && f.closure == b.Closure
	if ok && d.read[name] {
		return f, nil
	}
	data, err := b.read(ctx, r.Artifact)
	if err != nil {
		return f, err
	}
	if ok {
		err = r.sameBytes(data)
	} else {
		f, err = b.newFacts(r, data)
	}
	if err != nil {
		return f, err
	}
	if d.facts == nil {
		d.facts = map[record.Hash]facts{}
	}
	d.facts[name], d.read[name] = f, true
	return f, nil
}

// newFacts decodes the artifact of r, with every check that needs nothing else: also that
// each claim in it builds on the one before.
func (b Baseline) newFacts(r Range, data []byte) (facts, error) {
	f := facts{cluster: b.Cluster, closure: b.Closure, of: r, ids: make([]fsapi.UUID, 0, min(r.Last-r.First+1, uint64(len(data))))}
	err := b.decodeClaims(r, data, func(c logicalview.Claim) error {
		if len(f.ids) == 0 {
			if c.Stage.Previous != nil {
				before := *c.Stage.Previous
				f.previous = &before
			}
		} else if err := follows(c.Stage.Slot.Serial, c.Stage.Previous, f.last); err != nil {
			return err
		}
		f.ids, f.last = append(f.ids, c.Stage.Claim), c.Evidence.Selected
		return nil
	})
	return f, err
}
