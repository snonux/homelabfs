package origintxn

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Independent review of r15 slice 6a.

// review6aEdit re-encodes the frame at ref in the journals and gives its new reference.
func review6aEdit(t *testing.T, in *RecoverInput, p *Prefix, ref record.NormalRef, edit func(*record.NormalRecord)) record.NormalRef {
	t.Helper()
	for i := range in.Journals {
		for k, raw := range in.Journals[i].Frames {
			if got, err := record.NormalReference(raw); err != nil || got != ref {
				continue
			}
			r, err := record.DecodeNormal(raw)
			if err != nil {
				t.Fatal(err)
			}
			edit(&r)
			if raw, err = record.EncodeNormal(r); err != nil {
				t.Fatal(err)
			}
			now, err := record.NormalReference(raw)
			if err != nil {
				t.Fatal(err)
			}
			in.Journals[i].Frames[k] = raw
			for s := range p.Sources {
				if last := p.Sources[s].Last; last != nil && *last == ref {
					p.Sources[s].Last = &now
				}
			}
			return now
		}
	}
	t.Fatal("no such frame")
	return ref
}

func review6aResult(t *testing.T, in RecoverInput, at record.SelectedRef) (ref record.NormalRef) {
	t.Helper()
	for _, j := range in.Journals {
		for _, raw := range j.Frames {
			r, err := record.DecodeNormal(raw)
			if err != nil {
				t.Fatal(err)
			}
			if x, ok := r.Payload.(record.NormalResult); ok && x.Selected == at {
				ref, _ = record.NormalReference(raw)
			}
		}
	}
	return ref
}

// review6aDied is what a recovery says of the frames of the prefix, had A died there.
func review6aDied(t *testing.T, in RecoverInput, p Prefix) error {
	t.Helper()
	hash, err := record.NormalAuthorityHash(in.Successor)
	if err != nil {
		t.Fatal(err)
	}
	own, err := p.evidence(&in, hash, nil)
	if err != nil {
		t.Fatal(err)
	}
	own.Baseline, own.Successor = in.Baseline, in.Successor
	own.Successor.RegistryRevision++
	own.Successor.Volumes = slices.Clone(own.Successor.Volumes)
	for i := range own.Successor.Volumes {
		own.Successor.Volumes[i].Epoch++
	}
	_, err = Recover(own)
	return err
}

// The last slot of the prefix is a TxnResult of origin W. A's certificate for it, whole in A's
// journal and named by O's result, says another outcome than O's choice, or names another choice.
// For an ordinary write of another origin that is a contradiction (lostChoice).
func TestReview6aACertificateAgainstTheChoice(t *testing.T) {
	for name, edit := range map[string]func(*record.SlotSelection){
		"as it is":        func(*record.SlotSelection) {},
		"another outcome": func(s *record.SlotSelection) { s.Outcome = 3 - s.Outcome },
		"another choice":  func(s *record.SlotSelection) { s.Choice.SHA256[0]++ },
	} {
		in, p, _ := runningPrefix(t)
		p.Sources = slices.Clone(p.Sources)
		old := p.Cut
		result := review6aResult(t, in, old)
		p.Cut.Certificate = review6aEdit(t, &in, &p, old.Certificate, func(r *record.NormalRecord) {
			s := r.Payload.(record.SlotSelection)
			edit(&s)
			r.Payload = s
		})
		review6aEdit(t, &in, &p, result, func(r *record.NormalRecord) {
			x := r.Payload.(record.NormalResult)
			x.Selected = p.Cut
			r.Payload = x
		})
		r, err := RecoverPrefix(in, p)
		if (err == nil) != (name == "as it is") {
			t.Errorf("%s: %v, %d effects; a recovery behind an A that died there: %v", name, err, len(r.Effects()), review6aDied(t, in, p))
		}
	}
}

// An earlier slot whose result names another certificate than A's journal has, below the place.
func TestReview6aAnEarlierResultOfAnotherCertificate(t *testing.T) {
	in, p, _ := runningPrefix(t)
	p.Sources = slices.Clone(p.Sources)
	for _, j := range in.Journals {
		for _, raw := range j.Frames {
			r, _ := record.DecodeNormal(raw)
			x, ok := r.Payload.(record.NormalResult)
			if !ok || x.Selected.Slot.Serial != p.Cut.Slot.Serial-1 {
				continue
			}
			ref, _ := record.NormalReference(raw)
			review6aEdit(t, &in, &p, ref, func(r *record.NormalRecord) {
				x.Selected.Certificate.SHA256[0]++
				r.Payload = x
			})
			if _, err := RecoverPrefix(in, p); err == nil {
				t.Errorf("slot K-1: a result that names a certificate which A's journal does not have is taken; a recovery behind an A that died there: %v", review6aDied(t, in, p))
			}
			return
		}
	}
}

// A place between the two halves of the closure's affinity: the facts there would say nothing of
// the half that is done, so it is refused.
func TestReview6aBetweenTheHalvesOfTheAffinity(t *testing.T) {
	in, _, _ := runningPrefix(t)
	var p Prefix
	half := uint64(0)
	slots := func(raw []byte) (serial uint64) {
		d, err := decode(raw)
		if err != nil {
			t.Fatal(err)
		}
		if _, g, named, _ := slotAuthority(d); named {
			switch x := d.rec.Payload.(type) {
			case record.OriginChoice:
				return x.Slot.Serial
			case record.NormalResult:
				return x.Selected.Slot.Serial
			}
			return g.header.Slot.Serial
		}
		if x, ok := d.rec.Payload.(record.SlotSelection); ok {
			return x.Slot.Serial
		}
		if x, ok := d.rec.Payload.(record.MemoryAcceptance); ok {
			return x.Slot.Serial
		}
		if g, err := decodeGrant(raw); err == nil {
			if _, ok := g.rec.Payload.(record.TxnAffinity); ok && half == 0 {
				half = g.header.Slot.Serial
			}
			return g.header.Slot.Serial
		}
		return 0
	}
	for _, j := range in.Journals {
		for _, raw := range j.Frames {
			slots(raw)
		}
	}
	for _, j := range in.Journals {
		cuts := map[record.OriginStream]*record.SourceCut{}
		done := map[record.OriginStream]bool{}
		for _, raw := range j.Frames {
			ref, _ := record.NormalReference(raw)
			if cuts[ref.Stream] == nil {
				cuts[ref.Stream] = &record.SourceCut{Stream: ref.Stream, Anchor: 1}
			}
			if done[ref.Stream] = done[ref.Stream] || slots(raw) > half; done[ref.Stream] {
				continue
			}
			cuts[ref.Stream].Through, cuts[ref.Stream].Last = ref.Sequence, &ref
			r, _ := record.DecodeNormal(raw)
			if x, ok := r.Payload.(record.SlotSelection); ok && x.Slot.Serial == half {
				p.Cut = record.SelectedRef{Slot: x.Slot, Certificate: ref}
			}
		}
		for _, c := range cuts {
			p.Sources = append(p.Sources, *c)
		}
	}
	if _, err := RecoverPrefix(in, p); !errors.Is(err, ErrUnsupported) || !strings.Contains(err.Error(), "within the closure's affinity") {
		t.Errorf("slot %d, between the halves: %v", half, err)
	}
}
