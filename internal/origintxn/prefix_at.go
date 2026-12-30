package origintxn

import (
	"bytes"
	"cmp"
	"fmt"
	"maps"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// PrefixAt is the prefix of the authority a, which still runs, up to its slot serial: each stream
// up to the last frame of a slot up to there. from is the start that the prefix begins at, or nil.
// Every node that has these slots finds the same place, whatever else its journals have by then:
// a stream with nothing of these slots is left out, and Within takes its frames away too.
//
// Between those frames lie the checkpoints that a receiver writes of its copies (NormalFrontier), and they name
// frames of other streams. Each stream is read up to those too. None of them is of a later slot: A grants
// one only when the result of the slot before is protected, so all that is named here was written before that.
//
// It only finds the place. That the slots are whole is for RecoverPrefix to say.
func PrefixAt(a record.NormalAuthority, from *Start, journals []Journal, serial uint64) (Prefix, error) {
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		return Prefix{}, err
	}
	c, b := &lineage{hash: hash, authority: a}, from.within(hash)
	cuts := map[record.OriginStream]record.SourceCut{}
	if b != nil {
		for stream, s := range b.sources {
			s.Anchor = b.anchor(stream)
			cuts[stream] = s
		}
	}
	var p Prefix
	frontiers := map[record.OriginStream][]decoded{}
	for _, j := range journals {
		for _, raw := range j.Frames {
			d, err := decode(raw)
			if err != nil {
				return p, fmt.Errorf("%w: %v", ErrContradiction, err)
			}
			if !c.has(d.ref.Stream) {
				continue
			}
			if d.ref.Kind == record.NormalFrontierKind {
				frontiers[d.ref.Stream] = append(frontiers[d.ref.Stream], d)
			}
			slot, ok, err := slotNamed(d)
			if err != nil {
				return p, fmt.Errorf("%w: %v", ErrContradiction, err)
			}
			if !ok || slot.Authority != hash || slot.Serial > serial {
				continue
			}
			if _, is := d.rec.Payload.(record.SlotSelection); is && slot.Serial == serial {
				p.Cut = record.SelectedRef{Slot: slot, Certificate: d.ref}
			}
			s, listed := cuts[d.ref.Stream]
			if !listed {
				s = record.SourceCut{Stream: d.ref.Stream, Anchor: b.anchor(d.ref.Stream)}
			}
			if d.ref.Sequence > s.Through {
				s.Through, s.Last = d.ref.Sequence, &d.ref
			}
			cuts[d.ref.Stream] = s
		}
	}
	if p.Cut.Slot.Serial == 0 {
		return Prefix{}, fmt.Errorf("%w: no certificate of A for slot %d", ErrWaiting, serial)
	}
	widen(cuts, frontiers, func(stream record.OriginStream) (record.SourceCut, bool) {
		return record.SourceCut{Stream: stream, Anchor: b.anchor(stream)}, c.has(stream)
	})
	p.Sources = slices.SortedFunc(maps.Values(cuts), func(x, y record.SourceCut) int { return compareSources(x.Stream, y.Stream) })
	return p, nil
}

// widen moves cuts on until they have all that the frontiers within them name. first is the cut of a stream
// that has none yet, and whether it is one of the authority. That each named frame is here is for RecoverPrefix.
func widen(cuts map[record.OriginStream]record.SourceCut, frontiers map[record.OriginStream][]decoded, first func(record.OriginStream) (record.SourceCut, bool)) {
	for more := true; more; {
		more = false
		for stream, list := range frontiers {
			frontiers[stream] = slices.DeleteFunc(list, func(d decoded) bool {
				if d.ref.Sequence > cuts[stream].Through {
					return false
				}
				for _, ref := range typedRefs(d.rec.Payload) {
					s, listed := cuts[ref.Stream]
					if !listed {
						if s, listed = first(ref.Stream); !listed {
							continue
						}
					}
					if ref.Sequence > s.Through {
						s.Through, s.Last, more = ref.Sequence, &ref, true
						cuts[ref.Stream] = s
					}
				}
				return true
			})
		}
	}
}

// slotNamed is the slot that a frame of the slot itself names: its grant, fragment, choice,
// certificate or result. What a memory holder accepted is none of them: it can come later.
func slotNamed(d decoded) (record.OrderedSlot, bool, error) {
	switch p := d.rec.Payload.(type) {
	case record.OriginFragment:
		g, err := decodeGrant(p.GrantBytes)
		return g.header.Slot, err == nil, err
	case record.OriginChoice:
		return p.Slot, true, nil
	case record.SlotSelection:
		return p.Slot, true, nil
	case record.NormalResult:
		return p.Selected.Slot, true, nil
	case record.NormalGrant:
		return p.Slot, true, nil
	}
	h, ok := record.PhaseGrant(d.rec.Payload)
	return h.Slot, ok, nil
}

func compareSources(a, b record.OriginStream) int {
	return cmp.Or(bytes.Compare(a.Volume[:], b.Volume[:]), bytes.Compare(a.Origin[:], b.Origin[:]), bytes.Compare(a.Journal[:], b.Journal[:]))
}

// Within are the journals with only those frames of the running authority a that the prefix has:
// from the frame at each anchor up to each cut. Frames of other authorities stay.
func (p Prefix) Within(a record.NormalAuthority, journals []Journal) ([]Journal, error) {
	c := &lineage{authority: a}
	out := make([]Journal, len(journals))
	for i, j := range journals {
		out[i].Node = j.Node
		for _, raw := range j.Frames {
			ref, err := record.NormalReference(raw)
			if err != nil {
				return nil, fmt.Errorf("%w: %v", ErrContradiction, err)
			}
			k := slices.IndexFunc(p.Sources, func(s record.SourceCut) bool { return s.Stream == ref.Stream })
			if !c.has(ref.Stream) || k >= 0 && ref.Sequence >= p.Sources[k].Anchor && ref.Sequence <= p.Sources[k].Through {
				out[i].Frames = append(out[i].Frames, raw)
			}
		}
	}
	return out, nil
}
