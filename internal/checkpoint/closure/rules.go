package closure

import (
	"git.buetow.org/homelabfs/internal/journal/record"
)

// ResultObservation states (Normal-format.md).
const (
	resultPending  uint8 = 1
	resultTerminal uint8 = 3
)

// sourceIndex maps each listed stream to its source cut.
type sourceIndex map[record.OriginStream]record.SourceCut

// covers reports whether ref's frame lies in a listed stream within the
// archived range [Anchor, Through]. A frame below Anchor is in no archive of
// this checkpoint chain, so it cannot be covered either.
func (s sourceIndex) covers(ref record.NormalRef) bool {
	c, ok := s[ref.Stream]
	return ok && ref.Sequence >= c.Anchor && ref.Sequence <= c.Through
}

func (s sourceIndex) require(what string, refs ...record.NormalRef) error {
	for _, r := range refs {
		if !s.covers(r) {
			return refuse(RuleCoverage, "%s frame %s:%d is outside every listed source cut", what, r.Stream.Origin, r.Sequence)
		}
	}
	return nil
}

// checkSources indexes the source cuts, requires every listed stream to
// belong to a member volume of this cluster, and requires every stream of
// the obligation inventory to be listed.
func checkSources(m record.ClosureCheckpoint, in Inputs) (sourceIndex, error) {
	members := map[record.UUID]bool{}
	for _, v := range in.Authority.Volumes {
		members[v.Volume] = true
	}
	cuts := sourceIndex{}
	for _, s := range m.Sources {
		if s.Stream.Cluster != m.Cluster || !members[s.Stream.Volume] {
			return nil, refuse(RuleSources, "stream of origin %s is not of a member volume", s.Stream.Origin)
		}
		cuts[s.Stream] = s
	}
	for _, r := range in.Required {
		if _, ok := cuts[r]; !ok {
			return nil, refuse(RuleObligation, "obligated stream of origin %s is not listed", r.Origin)
		}
	}
	return cuts, nil
}

// checkSlots requires Slots to be exactly the selected serials after the
// predecessor's K through K, the last one K's certificate, each slot's
// selection and grant written by K's sequencer lifetime in one stream, its
// choice, fragment and result from one origin stream, and every mapped frame
// covered. A selection's predecessor always has the same authority and
// sequencer (validPredecessor), so every slot of a chain ending at K is
// written by K's sequencer; VerifyFrames binds this to the selection bytes.
//
// With followed and without the named predecessor the mapping begins where it begins.
func checkSlots(m record.ClosureCheckpoint, cuts sourceIndex, pred *predecessor, followed bool) error {
	if followed && pred == nil && m.Predecessor != nil {
		if len(m.Slots) == 0 {
			return nil // K is the predecessor's
		}
		return checkMapping(m, cuts, m.Slots[0].Serial)
	}
	start, err := firstSerial(m, pred)
	if err != nil {
		return err
	}
	if len(m.Slots) == 0 {
		if pred == nil || pred.Cut != m.Cut {
			return refuse(RuleSlots, "no slots, but K is not the predecessor's K")
		}
		return nil
	}
	return checkMapping(m, cuts, start)
}

// checkMapping wants the slots from start through K.
func checkMapping(m record.ClosureCheckpoint, cuts sourceIndex, start uint64) error {
	for i, s := range m.Slots {
		if s.Serial != start+uint64(i) {
			return refuse(RuleSlots, "slot serial %d, want %d", s.Serial, start+uint64(i))
		}
		if s.Selection.Stream != s.Grant.Stream || s.Choice.Stream != s.Fragment.Stream || s.Result != nil && s.Result.Stream != s.Choice.Stream {
			return refuse(RuleSlots, "slot %d mixes streams", s.Serial)
		}
		if s.Selection.Creator != m.Cut.Slot.Sequencer || s.Grant.Creator != m.Cut.Slot.Sequencer {
			return refuse(RuleSlots, "slot %d selection or grant is not written by K's sequencer", s.Serial)
		}
		refs := []record.NormalRef{s.Selection, s.Grant, s.Fragment, s.Choice}
		if s.Result != nil {
			refs = append(refs, *s.Result)
		}
		if err := cuts.require("slot", refs...); err != nil {
			return err
		}
	}
	last := m.Slots[len(m.Slots)-1]
	if last.Serial != m.Cut.Slot.Serial || last.Selection != m.Cut.Certificate {
		return refuse(RuleSlots, "last slot is not K")
	}
	return nil
}

// firstSerial is 1 from genesis or when the predecessor's K is of another
// authority or sequencer lifetime, otherwise one past the predecessor's K;
// a named predecessor must be supplied and match the digest exactly.
func firstSerial(m record.ClosureCheckpoint, pred *predecessor) (uint64, error) {
	if m.Predecessor == nil {
		if pred != nil {
			return 0, refuse(RuleSlots, "predecessor supplied but not named")
		}
		return 1, nil
	}
	if pred == nil {
		return 0, refuse(RuleSlots, "named predecessor not supplied")
	}
	d, err := pred.digest()
	if err != nil || d != *m.Predecessor || pred.Closure != m.Closure || pred.Cluster != m.Cluster {
		return 0, refuse(RuleSlots, "predecessor digest or closure differs")
	}
	if pred.Cut.Slot.Authority != m.Cut.Slot.Authority || pred.Cut.Slot.Sequencer != m.Cut.Slot.Sequencer {
		return 1, nil // a new lineage: its chain restarts at serial 1
	}
	return pred.Cut.Slot.Serial + 1, nil
}

// checkPromise: Promise is evidence only (RC01 P1, P3): it must equal the
// latest promise ref of the authority lineage that the caller supplies, and
// it never raises or replaces a participant's promise floor.
func checkPromise(m record.ClosureCheckpoint, _ sourceIndex, want *record.NormalRef) error {
	if (m.Promise == nil) != (want == nil) || m.Promise != nil && *m.Promise != *want {
		return refuse(RulePromise, "promise is not the supplied latest promise of the lineage")
	}
	return nil
}

// checkIssued: K is the newest selected slot when the capture gate closes,
// so the issued grants without a selected result are exactly those above K:
// IssuedThrough-K of them, all issued by K's sequencer and none a slot grant.
func checkIssued(m record.ClosureCheckpoint, cuts sourceIndex) error {
	k := m.Cut.Slot
	if m.IssuedThrough < k.Serial || uint64(len(m.Unresolved)) != m.IssuedThrough-k.Serial {
		return refuse(RuleIssued, "%d unresolved grants for issued %d above K %d", len(m.Unresolved), m.IssuedThrough, k.Serial)
	}
	selected := map[record.NormalRef]bool{}
	for _, s := range m.Slots {
		selected[s.Grant] = true
	}
	for _, u := range m.Unresolved {
		if u.Kind != record.NormalGrantKind || u.Creator != k.Sequencer || selected[u] {
			return refuse(RuleIssued, "unresolved %s:%d is not an unselected grant of K's sequencer", u.Stream.Origin, u.Sequence)
		}
	}
	return cuts.require("unresolved", m.Unresolved...)
}

// checkResults: one observation per unresolved grant, in the same order,
// PENDING or INDETERMINATE. TERMINAL needs a selected result, which an
// unresolved grant under the capture gate cannot have.
func checkResults(m record.ClosureCheckpoint, _ sourceIndex) error {
	if len(m.Results) != len(m.Unresolved) {
		return refuse(RuleResults, "%d observations for %d unresolved grants", len(m.Results), len(m.Unresolved))
	}
	for i, r := range m.Results {
		if r.Grant != m.Unresolved[i] || r.State == resultTerminal {
			return refuse(RuleResults, "observation %d is not an open observation of unresolved grant %d", i, i)
		}
	}
	return nil
}

// checkGraph: every unresolved grant has a dependency node, and every node
// frame and dependency is covered.
func checkGraph(m record.ClosureCheckpoint, cuts sourceIndex) error {
	nodes := map[record.NormalRef]bool{}
	for _, n := range m.Graph {
		nodes[n.Frame] = true
		if err := cuts.require("graph", append([]record.NormalRef{n.Frame}, n.Dependencies...)...); err != nil {
			return err
		}
	}
	for _, u := range m.Unresolved {
		if !nodes[u] {
			return refuse(RuleGraph, "unresolved %s:%d has no graph node", u.Stream.Origin, u.Sequence)
		}
	}
	return nil
}

func checkArchive(m record.ClosureCheckpoint, cuts sourceIndex) error {
	for _, a := range m.Archive {
		c, ok := cuts[a.Stream]
		if !ok || a.First < c.Anchor || a.Last > c.Through {
			return refuse(RuleArchive, "archive %s outside the listed cut of origin %s", a.Artifact.Name, a.Stream.Origin)
		}
	}
	return nil
}

func checkPins(m record.ClosureCheckpoint, cuts sourceIndex) error {
	for _, p := range m.Pins {
		if _, ok := cuts[p.Stream]; !ok {
			return refuse(RulePins, "pin category %d names unlisted origin %s", p.Category, p.Stream.Origin)
		}
	}
	return nil
}

// checkPolicies: a policy ref must be a ReplicaPolicy (kind 33), which no
// NormalRef can name until RC18 defines it, so any policy is refused today.
func checkPolicies(m record.ClosureCheckpoint, _ sourceIndex) error {
	if len(m.Policies) != 0 {
		return refuse(RulePolicies, "ReplicaPolicy (kind 33) is not defined yet (RC18)")
	}
	return nil
}
