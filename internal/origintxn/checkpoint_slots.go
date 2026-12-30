package origintxn

import (
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

type sealedEnds map[record.OriginStream]selection.End

func (e sealedEnds) contains(ref record.NormalRef) bool {
	return ref.Sequence != 0 && e[ref.Stream].Frames[ref.Sequence] == ref
}

// Each artifact the current store writes holds one sealed instance. Check
// even frames outside the slot mappings against the original sealed journal.
// Neither the archive nor a matching seal substitutes for a missing journal.
func (e sealedEnds) checkArchives(input RecoverInput) error {
	list, data := input.Checkpoint.Manifest.Archive, input.Archives
	if input.ArchiveThrough != nil && (len(input.ArchiveThrough) == 0 || data == nil) {
		return fmt.Errorf("%w: archive coverage needs streams and bytes", ErrContradiction)
	}
	if data == nil {
		return nil
	}
	if len(data) != len(list) {
		return fmt.Errorf("%w: checkpoint archive count differs", ErrContradiction)
	}
	seen := make(map[record.ArtifactRef]bool, len(list))
	for _, a := range list {
		raw, ok := data[a.Artifact]
		if !ok || seen[a.Artifact] || closurestore.Reference(raw) != a.Artifact {
			return fmt.Errorf("%w: checkpoint archive bytes for %q", ErrContradiction, a.Artifact.Name)
		}
		seen[a.Artifact] = true
		in, refs, err := closurestore.DecodeArchive(a.Stream, raw)
		if err != nil || uint64(in.Index) != a.FirstIndex || a.FirstIndex != a.LastIndex || in.First != a.First || in.Last != a.Last {
			return fmt.Errorf("%w: checkpoint archive instance for %q", ErrContradiction, a.Artifact.Name)
		}
		for _, ref := range refs {
			if !e.contains(ref) {
				return fmt.Errorf("%w: checkpoint archive %q differs from journal at %d", ErrContradiction, a.Artifact.Name, ref.Sequence)
			}
		}
	}
	return e.checkArchiveThrough(list, input.ArchiveThrough)
}

// The manifest orders each stream by instance. After checkArchives has
// verified all its bytes, count consecutive instances from zero and frames
// from one up to each requested boundary. A later gap is outside the proof.
func (e sealedEnds) checkArchiveThrough(list []record.ArchiveRef, through map[record.OriginStream]uint64) error {
	if through == nil {
		return nil
	}
	type prefix struct{ instances, last uint64 }
	proved := make(map[record.OriginStream]prefix)
	for _, a := range list {
		end, requested := through[a.Stream]
		if !requested || a.First > end {
			continue
		}
		p := proved[a.Stream]
		if a.FirstIndex != p.instances || a.First != p.last+1 || a.Last > end {
			return fmt.Errorf("%w: archive %q does not fit the requested prefix through %d", ErrContradiction, a.Artifact.Name, end)
		}
		proved[a.Stream] = prefix{instances: p.instances + 1, last: a.Last}
	}
	for stream, end := range through {
		if end == 0 || end > e[stream].Through || proved[stream].last != end {
			return fmt.Errorf("%w: no sealed archive prefix for %v through %d", ErrContradiction, stream, end)
		}
	}
	return nil
}

// Only the origin's own sealed journal counts here. An unsealed equivalent
// may suffice for replay, but cannot prove a durable checkpoint cut.
func (c *lineage) checkpointSources(m record.ClosureCheckpoint) (sealedEnds, error) {
	ends := sealedEnds{}
	listed := make(map[record.OriginStream]bool)
	for _, d := range c.disks {
		for _, e := range d.Ends {
			if e.Stream.Origin != d.Node {
				continue
			}
			// A second end could replace the one selection read, even
			// when one of the two says the stream was empty.
			if listed[e.Stream] {
				return nil, fmt.Errorf("%w: duplicate checkpoint journal end for %v", ErrContradiction, e.Stream)
			}
			listed[e.Stream] = true
			if e.Through != 0 {
				ends[e.Stream] = e
			}
		}
	}
	seen := map[record.OriginStream]record.SourceCut{}
	sealed := ends
	if c.behind != nil {
		var err error
		if ends, err = c.endsInside(m, sealed); err != nil {
			return nil, err
		}
	}
	for _, s := range m.Sources {
		e := ends[s.Stream]
		_, duplicate := seen[s.Stream]
		if s.Anchor != 1 || s.Through != e.Through || !c.currentSource(s.Stream) || duplicate {
			return nil, fmt.Errorf("%w: checkpoint source %v differs from sealed journal (through %d, sealed %d, current %t)", ErrContradiction, s.Stream, s.Through, e.Through, c.currentSource(s.Stream))
		}
		seen[s.Stream] = s
		if s.Through != 0 && (e.First != 1 || s.Last == nil || *s.Last != e.Frames[e.Through]) {
			return nil, fmt.Errorf("%w: checkpoint source end differs from sealed frame", ErrContradiction)
		}
	}
	for stream := range sealed {
		if _, ok := seen[stream]; !ok {
			return nil, fmt.Errorf("%w: checkpoint omits a sealed stream", ErrContradiction)
		}
	}
	if err := checkRetentionSources(m, seen); err != nil {
		return nil, err
	}
	return ends, nil
}

// Match the E6 archive and pin rules at capture. An empty listed stream
// may carry a pin. No archive bytes or release authority follow from this.
func checkRetentionSources(m record.ClosureCheckpoint, cuts map[record.OriginStream]record.SourceCut) error {
	for _, a := range m.Archive {
		s, ok := cuts[a.Stream]
		if !ok || a.First < s.Anchor || a.Last > s.Through {
			return fmt.Errorf("%w: checkpoint archive %q outside source cut", ErrContradiction, a.Artifact.Name)
		}
	}
	for _, p := range m.Pins {
		if _, ok := cuts[p.Stream]; !ok {
			return fmt.Errorf("%w: checkpoint pin names an unlisted stream", ErrContradiction)
		}
	}
	return nil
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
