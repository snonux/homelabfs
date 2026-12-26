package origintxn

import (
	"fmt"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"slices"
)

type sealedEnds map[record.OriginStream]selection.End

func (e sealedEnds) contains(ref record.NormalRef) bool {
	return ref.Sequence != 0 && e[ref.Stream].Frames[ref.Sequence] == ref
}

// Only the origin's own sealed journal counts here. An unsealed equivalent
// may suffice for replay, but cannot prove a durable checkpoint cut.
func (c *lineage) checkpointSources(sources []record.SourceCut) (sealedEnds, error) {
	ends := sealedEnds{}
	for _, d := range c.disks {
		for _, e := range d.Ends {
			if e.Stream.Origin == d.Node && e.Through != 0 {
				ends[e.Stream] = e
			}
		}
	}
	seen := map[record.OriginStream]bool{}
	for _, s := range sources {
		e := ends[s.Stream]
		if s.Anchor != 1 || s.Through != e.Through || !c.currentSource(s.Stream) || seen[s.Stream] {
			return nil, fmt.Errorf("%w: checkpoint source %v differs from sealed journal (through %d, sealed %d, current %t)", ErrContradiction, s.Stream, s.Through, e.Through, c.currentSource(s.Stream))
		}
		seen[s.Stream] = true
		if s.Through != 0 && (e.First != 1 || s.Last == nil || *s.Last != e.Frames[e.Through]) {
			return nil, fmt.Errorf("%w: checkpoint source end differs from sealed frame", ErrContradiction)
		}
	}
	for stream := range ends {
		if !seen[stream] {
			return nil, fmt.Errorf("%w: checkpoint omits a sealed stream", ErrContradiction)
		}
	}
	return ends, nil
}

func (c *lineage) currentSource(s record.OriginStream) bool {
	a := c.authority
	return a.Cluster == s.Cluster && slices.Contains(a.Admitted, s.Origin) && slices.ContainsFunc(a.Volumes, func(v record.NormalVolume) bool {
		return s.Volume == v.Volume && s.Epoch == v.Epoch && s.Generation == v.Generation && s.Configuration == v.Configuration
	})
}

func (c *lineage) checkpointSlots(m record.ClosureCheckpoint, ends sealedEnds) error {
	volumes := map[record.UUID]record.SelectedRef{}
	seen := map[record.NormalRef]bool{}
	var prior *record.SelectedRef
	for i, s := range m.Slots {
		g := c.grants[c.cut[i].Grant]
		if seen[s.Selection] || s.Serial != c.cut[i].Serial || s.Grant != g.ref || s.Choice != c.chosen[g.ref] || !c.matchesMapping(s, ends) {
			return fmt.Errorf("%w: checkpoint mapping at slot %d", ErrContradiction, i+1)
		}
		if p := g.header.Predecessor; (p == nil) != (prior == nil) || p != nil && *p != *prior {
			return fmt.Errorf("%w: checkpoint predecessor at slot %d", ErrContradiction, i+1)
		}
		seen[s.Selection] = true
		prior = &record.SelectedRef{Slot: g.header.Slot, Certificate: s.Selection}
		volumes[g.header.Origin.Volume] = *prior
	}
	for i, v := range c.authority.Volumes {
		if m.Volumes[i] != (record.VolumeCut{Volume: v.Volume, Generation: v.Generation, Cut: volumes[v.Volume]}) {
			return fmt.Errorf("%w: checkpoint volume cut", ErrContradiction)
		}
	}
	if !slices.Equal(m.Decisions, c.checkpointDecisions()) {
		return fmt.Errorf("%w: checkpoint open decisions", ErrContradiction)
	}
	return nil
}

func (c *lineage) matchesMapping(s record.SlotMapping, ends sealedEnds) bool {
	if !ends.contains(s.Selection) || s.Selection.Creator != c.authority.Sequencer || s.Selection.Kind != record.NormalSelectionKind ||
		!ends.contains(s.Grant) || !ends.contains(s.Choice) || !ends.contains(s.Fragment) {
		return false
	}
	if !slices.ContainsFunc(c.choices, func(x selection.Choice) bool {
		return x.Ref == s.Choice && x.Grant == s.Grant && slices.Contains(x.Fragments, s.Fragment)
	}) {
		return false
	}
	var result record.NormalRef
	for _, x := range c.results {
		if x.Grant == s.Grant && x.Ref.Sequence > result.Sequence {
			result = x.Ref
		}
	}
	if s.Result == nil {
		return result == (record.NormalRef{})
	}
	// K has no successor grant to authenticate its certificate. The exact
	// origin result must name this slot and certificate, including at K.
	return *s.Result == result && ends.contains(result) && c.resultSelections[result] == (record.SelectedRef{Slot: c.grants[s.Grant].header.Slot, Certificate: s.Selection})
}

func (c *lineage) checkpointDecisions() []record.NormalRef {
	terminal := map[record.RequestID]bool{}
	selected := map[record.NormalRef]record.RequestID{}
	for _, s := range c.cut {
		if id, ok := idOf(c.grants[s.Grant].rec.Payload); ok && s.Outcome == selection.OutcomeCommit {
			selected[s.Grant] = id.Request
			if s.Grant.Kind == record.TxnResultKind {
				terminal[id.Request] = true
			}
		}
	}
	var out []record.NormalRef
	for g, id := range selected {
		if !terminal[id] {
			out = append(out, g)
		}
	}
	slices.SortFunc(out, compareRefs)
	return out
}
