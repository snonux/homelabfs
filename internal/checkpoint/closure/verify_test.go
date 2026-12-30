package closure

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

func inputs() Inputs {
	return Inputs{Authority: authority(), Promise: ptr(ref(nodeA, 1, record.NormalPromiseKind))}
}

func requireRule(t *testing.T, err error, rule Rule) {
	t.Helper()
	var r *Refusal
	if !errors.As(err, &r) || r.Rule != rule {
		t.Fatalf("got %v, want refusal %s", err, rule)
	}
}

func TestVerifyAcceptsCompleteManifest(t *testing.T) {
	m := manifest(t)
	if err := Verify(m, inputs()); err != nil {
		t.Fatal(err)
	}
	raw, err := record.EncodeClosureCheckpoint(m)
	if err != nil {
		t.Fatal(err)
	}
	d, err := record.ClosureCheckpointDigest(m)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyObject(raw, d, inputs()); err != nil {
		t.Fatal(err)
	}
	d[0] ^= 1
	if _, err := VerifyObject(raw, d, inputs()); err == nil {
		t.Fatal("wrong digest accepted")
	}
}

// The W2 case (Checkpoints.md "Ordered closure checkpoint"): K selects the
// first fragment of W2, an origin outside R. A manifest that lists only W1's
// and A's streams, at their latest local positions, is incomplete.
func TestVerifyRefusesManifestMissingOutsideOrigin(t *testing.T) {
	m := manifest(t)
	m.Sources = []record.SourceCut{m.Sources[0], m.Sources[1]} // drop D (W2)
	m.Archive = nil
	m.Graph[0].Dependencies = nil
	requireRule(t, Verify(m, inputs()), RuleCoverage)
}

func TestVerifyRefusesOutsideOriginCutBelowFragment(t *testing.T) {
	m := manifest(t)
	m.Sources[2] = source(nodeD, 1, record.NormalOpen) // W2 listed, but below its fragment at 2
	m.Archive = nil
	requireRule(t, Verify(m, inputs()), RuleCoverage)
}

// An outside-R origin still in the obligation inventory must be listed even
// when no new slot selects one of its fragments.
func TestVerifyRefusesManifestMissingObligatedOrigin(t *testing.T) {
	in := inputs()
	in.Required = []record.OriginStream{stream(nodeE)}
	requireRule(t, Verify(manifest(t), in), RuleObligation)
	m := manifest(t)
	m.Sources = append(m.Sources, record.SourceCut{Stream: stream(nodeE), Anchor: 1})
	if err := Verify(m, in); err != nil {
		t.Fatalf("listed obligated origin with an empty cut: %v", err)
	}
}

// A source cut is not a selected cut: D's cut lies past its selected frames
// and A's past K's certificate, and nothing is inferred from either.
func TestVerifySourceCutIsNotSelectedCut(t *testing.T) {
	m := manifest(t)
	m.Sources[2] = source(nodeD, 40, record.NormalOpen)
	m.Archive[0].Last = 40
	if err := Verify(m, inputs()); err != nil {
		t.Fatal(err)
	}
}

func TestVerifyRefusals(t *testing.T) {
	cases := map[string]struct {
		rule   Rule
		mutate func(*record.ClosureCheckpoint)
	}{
		"other cluster":           {RuleIdentity, func(m *record.ClosureCheckpoint) { m.Cluster = id(0x99) }},
		"other closure":           {RuleIdentity, func(m *record.ClosureCheckpoint) { m.Closure = id(0x99) }},
		"other authority":         {RuleIdentity, func(m *record.ClosureCheckpoint) { m.Authority = hash(0x99) }},
		"missing volume":          {RuleVolumes, func(m *record.ClosureCheckpoint) { m.Volumes[0].Volume = id(0xf2) }},
		"volume generation":       {RuleVolumes, func(m *record.ClosureCheckpoint) { m.Volumes[0].Generation = id(0x23) }},
		"K not newest volume cut": {RuleCut, func(m *record.ClosureCheckpoint) { m.Cut.Slot.Serial = 3 }},
		"slot gap":                {RuleSlots, func(m *record.ClosureCheckpoint) { m.Slots = m.Slots[1:] }},
		"last slot not K": {RuleSlots, func(m *record.ClosureCheckpoint) {
			m.Slots[1].Selection = ref(nodeA, 5, record.NormalSelectionKind)
		}},
		"selection and grant in different streams": {RuleSlots, func(m *record.ClosureCheckpoint) {
			m.Slots[0].Selection = ref(nodeC, 1, record.NormalSelectionKind)
		}},
		// Review round 1: both refs in one origin stream must not pass.
		"selection and grant in W1's stream": {RuleSlots, func(m *record.ClosureCheckpoint) {
			m.Slots[0].Selection = ref(nodeC, 1, record.NormalSelectionKind)
			m.Slots[0].Grant = ref(nodeC, 1, record.NormalGrantKind)
		}},
		"selection and grant in outside-R W2's stream": {RuleSlots, func(m *record.ClosureCheckpoint) {
			m.Slots[0].Selection = ref(nodeD, 1, record.NormalSelectionKind)
			m.Slots[0].Grant = ref(nodeD, 1, record.NormalGrantKind)
		}},
		"selection by B": {RuleSlots, func(m *record.ClosureCheckpoint) {
			m.Slots[0].Selection = ref(nodeB, 3, record.NormalSelectionKind)
			m.Slots[0].Grant = ref(nodeB, 2, record.NormalGrantKind)
			m.Sources = append(m.Sources[:1], append([]record.SourceCut{source(nodeB, 3, record.NormalSelectionKind)}, m.Sources[1:]...)...)
		}},
		"volume cut of another sequencer": {RuleCut, func(m *record.ClosureCheckpoint) { m.Volumes[0].Cut.Slot.Sequencer = launch(nodeB) }},
		"volume cut of another authority": {RuleCut, func(m *record.ClosureCheckpoint) { m.Volumes[0].Cut.Slot.Authority = hash(0x98) }},
		"source of another cluster": {RuleSources, func(m *record.ClosureCheckpoint) {
			s := stream(nodeE)
			s.Cluster = id(0xc9)
			m.Sources = append(m.Sources, record.SourceCut{Stream: s, Anchor: 1})
		}},
		"archive below anchor": {RuleArchive, func(m *record.ClosureCheckpoint) {
			m.Sources[2].Anchor = 2
			m.Archive[0].First = 1
		}},
		"promise not the lineage's latest": {RulePromise, func(m *record.ClosureCheckpoint) {
			m.Promise = ptr(ref(nodeA, 9, record.NormalPromiseKind))
		}},
		"promise missing": {RulePromise, func(m *record.ClosureCheckpoint) { m.Promise = nil }},
		"choice and fragment split": {RuleSlots, func(m *record.ClosureCheckpoint) {
			m.Slots[0].Choice = ref(nodeD, 3, record.NormalChoiceKind)
		}},
		"result beyond source": {RuleCoverage, func(m *record.ClosureCheckpoint) {
			m.Slots[0].Result = ptr(ref(nodeC, 9, record.NormalResultKind))
		}},
		"source of foreign volume": {RuleSources, func(m *record.ClosureCheckpoint) {
			s := stream(nodeE)
			s.Volume = id(0xf2)
			m.Sources = append(m.Sources, record.SourceCut{Stream: s, Anchor: 1})
		}},
		"frame below anchor": {RuleCoverage, func(m *record.ClosureCheckpoint) { m.Sources[1].Anchor = 3 }},
		"issued below K":     {RuleIssued, func(m *record.ClosureCheckpoint) { m.IssuedThrough = 1 }},
		"unresolved missing": {RuleIssued, func(m *record.ClosureCheckpoint) { m.IssuedThrough = 4 }},
		"unresolved is selected": {RuleIssued, func(m *record.ClosureCheckpoint) {
			m.Unresolved = []record.NormalRef{ref(nodeA, 4, record.NormalGrantKind)}
			m.Results[0].Grant = m.Unresolved[0]
			m.Graph[0].Frame = m.Unresolved[0]
		}},
		"unresolved not by A": {RuleIssued, func(m *record.ClosureCheckpoint) {
			m.Unresolved = []record.NormalRef{ref(nodeC, 1, record.NormalGrantKind)}
			m.Results[0].Grant = m.Unresolved[0]
			m.Graph[0].Frame = m.Unresolved[0]
		}},
		"result per unresolved": {RuleResults, func(m *record.ClosureCheckpoint) { m.Results = nil }},
		"terminal unresolved": {RuleResults, func(m *record.ClosureCheckpoint) {
			m.Results[0].State, m.Results[0].Result = 3, ptr(ref(nodeC, 4, record.NormalResultKind))
		}},
		"unresolved without graph": {RuleGraph, func(m *record.ClosureCheckpoint) { m.Graph = nil }},
		"graph dependency uncovered": {RuleCoverage, func(m *record.ClosureCheckpoint) {
			m.Graph[0].Dependencies = []record.NormalRef{ref(nodeE, 1, record.NormalFragmentKind)}
		}},
		"archive of unlisted stream": {RuleArchive, func(m *record.ClosureCheckpoint) { m.Archive[0].Stream = stream(nodeE) }},
		"archive past through":       {RuleArchive, func(m *record.ClosureCheckpoint) { m.Archive[0].Last = 6 }},
		"pin of unlisted stream":     {RulePins, func(m *record.ClosureCheckpoint) { m.Pins[0].Stream = stream(nodeE) }},
		"policy before RC18": {RulePolicies, func(m *record.ClosureCheckpoint) {
			m.Policies = []record.NormalRef{ref(nodeA, 5, record.NormalGrantKind)}
		}},
		"predecessor without input": {RuleSlots, func(m *record.ClosureCheckpoint) {
			h := hash(0x77)
			m.Predecessor = &h
		}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			m := manifest(t)
			c.mutate(&m)
			requireRule(t, Verify(m, inputs()), c.rule)
		})
	}
}

// With a predecessor checkpoint, Slots lists only the slots after its K and
// the Predecessor digest names it exactly.
func TestVerifyPredecessorChain(t *testing.T) {
	first := manifest(t)
	first.Slots = first.Slots[:1]
	first.Cut = record.SelectedRef{Slot: record.OrderedSlot{Authority: first.Authority, Sequencer: launch(nodeA), Serial: 1}, Certificate: first.Slots[0].Selection}
	first.Volumes[0].Cut = first.Cut
	first.IssuedThrough = 2
	first.Unresolved = []record.NormalRef{ref(nodeA, 4, record.NormalGrantKind)}
	first.Results = []record.ResultObservation{{Grant: first.Unresolved[0], State: 1}}
	first.Graph = []record.RecoveryNode{{Frame: first.Unresolved[0]}}
	if err := Verify(first, inputs()); err != nil {
		t.Fatalf("first: %v", err)
	}
	d, err := record.ClosureCheckpointDigest(first)
	if err != nil {
		t.Fatal(err)
	}
	second := manifest(t)
	second.Checkpoint = id(0x02)
	second.Predecessor = &d
	second.Slots = second.Slots[1:]
	in := inputs()
	in.Predecessor = &first
	if err := Verify(second, in); err != nil {
		t.Fatalf("second: %v", err)
	}
	wrong := hash(0x55)
	second.Predecessor = &wrong
	requireRule(t, Verify(second, in), RuleSlots)
	second.Predecessor = &d
	second.Slots = manifest(t).Slots // repeats the predecessor's slot 1
	requireRule(t, Verify(second, in), RuleSlots)

	// Empty Slots only when K is the predecessor's K.
	same := first
	same.Checkpoint = id(0x03)
	same.Predecessor = &d
	same.Slots = nil
	if err := Verify(same, in); err != nil {
		t.Fatalf("empty slots at the predecessor's K: %v", err)
	}
	same.Cut.Certificate = ref(nodeA, 6, record.NormalSelectionKind)
	same.Volumes[0].Cut = same.Cut
	requireRule(t, Verify(same, in), RuleSlots)

	// A predecessor of another closure is refused.
	other := first
	other.Closure = id(0x99)
	od, err := record.ClosureCheckpointDigest(other)
	if err != nil {
		t.Fatal(err)
	}
	second = manifest(t)
	second.Predecessor = &od
	second.Slots = second.Slots[1:]
	in.Predecessor = &other
	requireRule(t, Verify(second, in), RuleSlots)
}

// A manifest that was verified beside its predecessor before needs that no more. Everything else
// is looked at again, and a predecessor that is there still counts.
func TestVerifyFollowed(t *testing.T) {
	d := hash(0x55)
	m := manifest(t)
	m.Predecessor = &d
	m.Slots = m.Slots[1:]
	in := inputs()
	requireRule(t, Verify(m, in), RuleSlots)
	in.Followed = true
	if err := Verify(m, in); err != nil {
		t.Fatal(err)
	}
	other := manifest(t)
	in.Predecessor = &other
	requireRule(t, Verify(m, in), RuleSlots)
	in.Predecessor = nil
	short := m
	short.Slots = manifest(t).Slots[:1] // ends before K
	requireRule(t, Verify(short, in), RuleSlots)
	gap := m
	gap.Slots = []record.SlotMapping{manifest(t).Slots[1], manifest(t).Slots[1]}
	requireRule(t, Verify(gap, in), RuleSlots)
}

// A selection chain never crosses an authority or sequencer lifetime
// (validPredecessor), so after a transition the new lineage restarts at
// serial 1 even with a predecessor checkpoint of the old lineage.
func TestVerifyPredecessorOfOldLineage(t *testing.T) {
	old := manifest(t)
	old.Cut.Slot.Authority = hash(0x31)
	old.Volumes[0].Cut = old.Cut
	d, err := record.ClosureCheckpointDigest(old)
	if err != nil {
		t.Fatal(err)
	}
	m := manifest(t)
	m.Checkpoint = id(0x02)
	m.Predecessor = &d
	in := inputs()
	in.Predecessor = &old
	if err := Verify(m, in); err != nil {
		t.Fatalf("new lineage from serial 1: %v", err)
	}
	m.Slots = m.Slots[1:]
	requireRule(t, Verify(m, in), RuleSlots)
}
