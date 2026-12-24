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
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"maps"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/storage"
)

// Decoded remembers claim artifacts for CheckClaims. The zero value knows none. It is not
// safe for concurrent use.
type Decoded struct {
	facts map[record.Hash]facts // by the hash of the artifact
	read  map[record.Hash]bool  // since the last Pass
	held  map[uint64]bool       // the slots whose claims are compared later (Hold)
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
	ids              []fsapi.UUID           // by slot
	whole            map[uint64]record.Hash // ClaimHash of the held slots, or nil
	done             positions
}

// Pass begins a new pass: every artifact is read again, once, the next time it is named.
func (d *Decoded) Pass() { d.read = map[record.Hash]bool{} }

// Hold names the slots whose claims somebody will compare with what the artifacts have
// (ClaimIn): those that a view still keeps. The hash of a whole claim is made when its
// artifact is decoded; one that was decoded before its slot was held is decoded again. What
// is held no longer is forgotten.
func (d *Decoded) Hold(slots map[uint64]bool) {
	d.held = slots
	for name, f := range d.facts {
		maps.DeleteFunc(f.whole, func(slot uint64, _ record.Hash) bool { return !slots[slot] })
		if len(f.whole) == 0 && f.whole != nil {
			f.whole = nil
			d.facts[name] = f
		}
	}
}

// ClaimIn returns the hash of the whole claim of slot in the artifact that ranges, those of
// one baseline, name for it. ok is false if that one was not read since the last Pass, or
// the slot is not held.
func (d *Decoded) ClaimIn(ranges []Range, slot uint64) (hash record.Hash, ok bool) {
	for _, r := range ranges {
		if r.First <= slot && slot <= r.Last && d.read[r.Artifact.SHA256] {
			hash, ok = d.facts[r.Artifact.SHA256].whole[slot]
		}
	}
	return hash, ok
}

// hashed reports whether f has the hash of every held slot of its range.
func (f facts) hashed(held map[uint64]bool) bool {
	for slot := range held {
		if _, ok := f.whole[slot]; !ok && f.of.First <= slot && slot <= f.of.Last {
			return false
		}
	}
	return true
}

// ClaimHash is the hash of all of c as an artifact has it: also of its result, its
// certificate, its evidence and its sources, which Claim.Digest leaves out.
func ClaimHash(c logicalview.Claim) (record.Hash, error) {
	raw, err := json.Marshal(c)
	return sha256.Sum256(raw), err
}

// FilesHash is the hash of the files of a snapshot, names, attributes and contents.
func FilesHash(s storage.Snapshot) (hash record.Hash, err error) {
	catalog, err := storage.EncodeFloored(s.Image, limits())
	if err != nil {
		return hash, err
	}
	h := sha256.New()
	for _, part := range append([][]byte{catalog}, s.Data...) {
		_, _ = h.Write(binary.BigEndian.AppendUint64(nil, uint64(len(part))))
		_, _ = h.Write(part)
	}
	h.Sum(hash[:0])
	return hash, nil
}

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
		return at.done.join(f.done)
	})
}

// factsOf reads the artifact of r unless this pass did, and decodes it unless d knows it
// as exactly this range.
func (b Baseline) factsOf(ctx context.Context, r Range, d *Decoded) (facts, error) {
	name := r.Artifact.SHA256
	f, ok := d.facts[name]
	ok = ok && f.of == r && f.cluster == b.Cluster && f.closure == b.Closure && f.hashed(d.held)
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
		f, err = b.newFacts(r, data, d.held)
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
// each claim in it builds on the one before. It keeps the hashes of the claims in held.
func (b Baseline) newFacts(r Range, data []byte, held map[uint64]bool) (facts, error) {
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
		if err := f.done.claim(c); err != nil {
			return err
		}
		if !held[c.Stage.Slot.Serial] {
			return nil
		}
		hash, err := ClaimHash(c)
		if f.whole == nil {
			f.whole = map[uint64]record.Hash{}
		}
		f.whole[c.Stage.Slot.Serial] = hash
		return err
	})
	return f, err
}
