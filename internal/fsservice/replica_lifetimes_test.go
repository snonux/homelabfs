package fsservice

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
)

// lifetimeRef is frame seq of node's journal, written by its launch.
func lifetimeRef(node, launch, journal byte, seq uint64, kind uint16) record.NormalRef {
	return record.NormalRef{Stream: record.OriginStream{Origin: record.UUID{node}, Journal: record.UUID{node, journal}}, Sequence: seq,
		Creator: record.Launch{Node: record.UUID{node}, Incarnation: record.UUID{node, launch}}, Kind: kind}
}

func lifetimeCut(last ...record.NormalRef) record.ClosureCheckpoint {
	m := record.ClosureCheckpoint{Cut: record.SelectedRef{Certificate: lifetimeRef(1, 1, 1, 9, record.NormalSelectionKind)}}
	for _, ref := range last {
		m.Sources = append(m.Sources, record.SourceCut{Stream: ref.Stream, Anchor: 1, Through: ref.Sequence, Last: &ref})
	}
	return m
}

const (
	kindReport = record.NormalLifetimeReportKind
	kindChoice = record.NormalChoiceKind
	kindResult = record.NormalResultKind
	kindGrant  = record.NormalGrantKind
	kindPart   = record.NormalFragmentKind
)

// Every case is a cut and the frames of the following publications. want
// is how many of them are taken before the first refusal.
func TestReplicaLifetimes(t *testing.T) {
	c := func(launch, journal byte, seq uint64) record.NormalRef {
		return lifetimeRef(3, launch, journal, seq, kindResult)
	}
	for name, tc := range map[string]struct {
		cut  []record.NormalRef
		next []record.NormalRef
		want int
	}{
		"one lifetime":                     {[]record.NormalRef{c(1, 1, 5)}, []record.NormalRef{c(1, 1, 6), c(1, 1, 8)}, 2},
		"position in the cut":              {[]record.NormalRef{c(1, 1, 5)}, []record.NormalRef{c(1, 1, 5)}, 0},
		"position used after the cut":      {nil, []record.NormalRef{c(1, 1, 5), c(1, 1, 5)}, 1},
		"restart after the cut":            {[]record.NormalRef{c(1, 1, 5)}, []record.NormalRef{c(1, 1, 6), c(2, 2, 1), c(2, 2, 2)}, 3},
		"restart before the cut":           {[]record.NormalRef{c(1, 1, 5), c(2, 2, 3)}, []record.NormalRef{c(2, 2, 4)}, 1},
		"position in the later journal":    {[]record.NormalRef{c(1, 1, 5), c(2, 2, 3)}, []record.NormalRef{c(2, 2, 3)}, 0},
		"second journal, first in the cut": {[]record.NormalRef{c(1, 1, 5)}, []record.NormalRef{c(1, 2, 6)}, 0},
		"second journal after the cut":     {nil, []record.NormalRef{c(1, 1, 1), c(1, 2, 2)}, 1},
		"earlier lifetime comes back":      {nil, []record.NormalRef{c(1, 1, 1), c(2, 2, 1), c(1, 1, 2)}, 2},
		"earlier lifetime of the cut comes back": {[]record.NormalRef{c(1, 1, 5), c(2, 2, 3)},
			[]record.NormalRef{c(2, 2, 4), c(1, 1, 6)}, 1},
		"another writer goes on in a journal": {[]record.NormalRef{c(1, 1, 5)}, []record.NormalRef{c(2, 1, 6)}, 0},
		"another writer after the cut":        {nil, []record.NormalRef{c(1, 1, 1), c(2, 1, 2)}, 1},
		// The successor closed journal 1 with its report. That neither binds
		// it to journal 1 nor leaves journal 1 to its predecessor.
		"successor reported":                 {[]record.NormalRef{lifetimeRef(3, 2, 1, 6, kindReport)}, []record.NormalRef{c(2, 2, 1)}, 1},
		"reported lifetime goes on":          {[]record.NormalRef{lifetimeRef(3, 2, 1, 6, kindReport)}, []record.NormalRef{c(1, 1, 7)}, 0},
		"the sequencer's journal of the cut": {nil, []record.NormalRef{lifetimeRef(1, 1, 2, 10, kindGrant)}, 0},
		"nodes do not disturb each other":    {[]record.NormalRef{c(1, 1, 5)}, []record.NormalRef{lifetimeRef(2, 1, 1, 1, kindResult), c(1, 1, 6), lifetimeRef(2, 2, 2, 1, kindResult), c(1, 1, 7)}, 4},
	} {
		t.Run(name, func(t *testing.T) {
			pos, err := cutPositions(lifetimeCut(tc.cut...), nil)
			if err != nil {
				t.Fatal(err)
			}
			got := 0
			for got < len(tc.next) && pos.take(tc.next[got]) {
				got++
			}
			if got != tc.want {
				t.Fatalf("took %d frames, want %d", got, tc.want)
			}
		})
	}
}

// The slots of the cut give the order of the lifetimes that wrote them,
// and bind each to its journal also where the last frame is a choice.
func TestReplicaLifetimesOfSlots(t *testing.T) {
	slot := func(serial uint64, part record.NormalRef) record.SlotMapping {
		return record.SlotMapping{Serial: serial, Grant: lifetimeRef(1, 1, 1, serial, kindGrant), Fragment: part}
	}
	m := lifetimeCut(lifetimeRef(3, 1, 1, 5, kindResult), lifetimeRef(3, 2, 2, 5, kindChoice))
	m.Slots = []record.SlotMapping{slot(1, lifetimeRef(3, 1, 1, 2, kindPart)), slot(2, lifetimeRef(3, 2, 2, 2, kindPart))}
	for name, tc := range map[string]struct {
		next record.NormalRef
		want bool
	}{
		"latest":         {lifetimeRef(3, 2, 2, 6, kindResult), true},
		"later still":    {lifetimeRef(3, 3, 3, 1, kindResult), true},
		"earlier":        {lifetimeRef(3, 1, 1, 6, kindResult), false},
		"second journal": {lifetimeRef(3, 2, 4, 6, kindResult), false},
	} {
		pos, err := cutPositions(m, nil)
		if err != nil {
			t.Fatal(err)
		}
		if pos.take(tc.next) != tc.want {
			t.Errorf("%s: want %v", name, tc.want)
		}
	}
}

// B's receipts for A's writes may stand in a stream beside B's journal, but
// in one only. A's own receipts belong into the journal of its grants.
func TestReplicaLifetimesReceipts(t *testing.T) {
	const receipt = record.NormalAcceptanceKind
	for name, tc := range map[string]struct {
		cut, next []record.NormalRef
		want      int
	}{
		"beside B's journal":  {[]record.NormalRef{lifetimeRef(2, 1, 1, 4, kindResult)}, []record.NormalRef{lifetimeRef(2, 1, 8, 1, receipt), lifetimeRef(2, 1, 1, 5, kindResult), lifetimeRef(2, 1, 8, 2, receipt)}, 3},
		"in B's journal":      {[]record.NormalRef{lifetimeRef(2, 1, 1, 4, receipt)}, []record.NormalRef{lifetimeRef(2, 1, 1, 5, kindResult), lifetimeRef(2, 1, 1, 6, receipt)}, 2},
		"in a second stream":  {nil, []record.NormalRef{lifetimeRef(2, 1, 8, 1, receipt), lifetimeRef(2, 1, 9, 2, receipt)}, 1},
		"moved since the cut": {[]record.NormalRef{lifetimeRef(2, 1, 1, 4, receipt)}, []record.NormalRef{lifetimeRef(2, 1, 8, 1, receipt)}, 0},
		"A's, beside A's own": {nil, []record.NormalRef{lifetimeRef(1, 1, 8, 1, receipt)}, 0},
	} {
		pos, err := cutPositions(lifetimeCut(tc.cut...), nil)
		if err != nil {
			t.Fatal(err)
		}
		got := 0
		for got < len(tc.next) && pos.take(tc.next[got]) {
			got++
		}
		if got != tc.want {
			t.Errorf("%s: took %d frames, want %d", name, got, tc.want)
		}
	}
}

// A successor's choice or result in a slot proves that the launch which
// staged the grant had ended, so no later slot can be its own.
func TestReplicaLifetimesSuccessorEndsSlot(t *testing.T) {
	result := lifetimeRef(3, 2, 1, 4, kindResult)
	for name, end := range map[string]record.SlotMapping{
		"choice": {Choice: lifetimeRef(3, 2, 1, 3, kindChoice), Result: &result},
		"result": {Choice: lifetimeRef(3, 1, 1, 2, kindChoice), Result: &result},
	} {
		first, second := end, record.SlotMapping{Serial: 2, Grant: lifetimeRef(1, 1, 1, 2, kindGrant), Fragment: lifetimeRef(3, 1, 1, 5, kindPart)}
		first.Serial, first.Grant, first.Fragment = 1, lifetimeRef(1, 1, 1, 1, kindGrant), lifetimeRef(3, 1, 1, 1, kindPart)
		m := lifetimeCut(result)
		m.Slots = []record.SlotMapping{first, second}
		if _, err := cutPositions(m, nil); !errors.Is(err, fsapi.Unsupported) {
			t.Errorf("%s: %v", name, err)
		}
		m.Slots = m.Slots[:1]
		pos, err := cutPositions(m, nil)
		if err != nil || pos.take(lifetimeRef(3, 1, 9, 1, kindResult)) || !pos.take(lifetimeRef(3, 2, 2, 1, kindResult)) {
			t.Errorf("%s: only the successor goes on, in its own journal: %v", name, err)
		}
	}
}

// No cut of a real history names two journals of one lifetime.
func TestReplicaLifetimesRefuseCut(t *testing.T) {
	slots := func(parts ...record.NormalRef) (out []record.SlotMapping) {
		for i, part := range parts {
			out = append(out, record.SlotMapping{Serial: uint64(i + 1), Grant: lifetimeRef(1, 1, 1, uint64(i+1), kindGrant), Fragment: part})
		}
		return out
	}
	one, two := lifetimeRef(3, 1, 1, 5, kindResult), lifetimeRef(3, 1, 2, 5, kindResult)
	back := lifetimeCut()
	back.Slots = slots(lifetimeRef(3, 1, 1, 1, kindPart), lifetimeRef(3, 2, 2, 1, kindPart), lifetimeRef(3, 1, 1, 3, kindPart))
	split := lifetimeCut(one)
	split.Slots = slots(lifetimeRef(3, 1, 2, 1, kindPart))
	for name, m := range map[string]record.ClosureCheckpoint{
		"two last frames": lifetimeCut(one, two), "slot in another journal": split, "slots return to an earlier lifetime": back,
		"certificate in another journal": lifetimeCut(lifetimeRef(1, 1, 2, 9, kindGrant)),
	} {
		if _, err := cutPositions(m, nil); !errors.Is(err, fsapi.Unsupported) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The search for A's seal of a journal's last writer starts at the certificate of the
// journal's last slot, listed or retired, and not at the cut, which may lie behind it.
func TestReplicaHandoverStartsAtTheLastSlotOfTheJournal(t *testing.T) {
	cert := func(seq uint64) record.NormalRef { return lifetimeRef(1, 1, 1, seq, record.NormalSelectionKind) }
	last := lifetimeRef(3, 1, 1, 5, kindResult)
	listed := lifetimeCut(last)
	listed.Slots = []record.SlotMapping{{Serial: 1, Selection: cert(3), Grant: lifetimeRef(1, 1, 1, 1, kindGrant), Fragment: lifetimeRef(3, 1, 1, 3, kindPart)}}
	retired := func(visit func(logicalview.Claim) error) error {
		return visit(logicalview.Claim{Stage: logicalview.Stage{Origin: last.Stream, OriginLaunch: last.Creator}, Evidence: &logicalview.Evidence{Selected: record.SelectedRef{Certificate: cert(2)}}})
	}
	for name, tc := range map[string]struct {
		m       record.ClosureCheckpoint
		retired logicalview.RetiredClaims
		want    uint64
	}{"listed": {listed, nil, 3}, "retired": {lifetimeCut(last), retired, 2}, "unknown": {lifetimeCut(last), nil, 9}} {
		pos, err := cutPositions(tc.m, tc.retired)
		next := record.Launch{Node: last.Creator.Node, Incarnation: record.UUID{3, 2}}
		if err != nil || !pos.grant(next, last.Stream) {
			t.Fatal(name, err)
		}
		if h := pos.moved[last.Stream]; h.Since.Sequence != tc.want || h.Old != last.Creator || h.Next != next || h.Last != 5 || h.Late != (name == "unknown") {
			t.Errorf("%s: %+v", name, h)
		}
	}
}
