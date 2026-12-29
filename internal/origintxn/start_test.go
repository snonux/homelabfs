package origintxn

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// An old fence of a node that came back stays in every later lineage. If the trace that
// refutes it lies below the start, the start's list of living nodes has to refute it.
func TestAStartRefutesAnOldFence(t *testing.T) {
	w := newSyncWorld(scenarios[0].begin(t))
	below, node := w.a, w.lc.Node
	fence := below.FenceLineage[0]
	hash, err := record.NormalAuthorityHash(below)
	if err != nil {
		t.Fatal(err)
	}
	later := &lineage{authority: below, hash: record.Hash{7}}
	later.all = []*lineage{later}
	start := func(nodes ...record.UUID) *Start {
		return &Start{Checkpoint: record.MixedClosureCheckpoint{Mixed: record.MixedChain{Start: &record.MixedStart{Alive: []record.MixedAlive{{Authority: hash, Nodes: nodes}}}}}}
	}
	other := below
	other.FenceLineage = []record.Hash{{0xaa}}
	unknown := below
	unknown.FenceLineage = append(slices.Clone(below.FenceLineage), record.Hash{0xbb})
	for name, c := range map[string]struct {
		start   *Start
		skipped record.NormalAuthority
		want    bool
	}{
		"no trace below":                              {start(below.Sequencer.Node), below, true},
		"alive below, under that fence":               {start(node), below, false},
		"alive below, under an authority without it":  {start(node), other, true},
		"an authority that the start says nothing of": {start(), unknown, false},
	} {
		in := RecoverInput{Start: c.start, skipped: []record.NormalAuthority{c.skipped},
			Equivalents: []Equivalent{{Authority: later.hash, Holder: below.OwnerPartner, Missing: node, Fence: fence}}}
		if got := later.fencedBefore(in, node); got != c.want {
			t.Errorf("%s: fenced %v", name, got)
		}
	}
}

// Below a start only the sessions know a retired number. The first unretired one is free.
func TestAStartKnowsRetiredRequests(t *testing.T) {
	floors := record.MixedSession{Principal: record.Principal{Subject: "u"}, Nonce: record.UUID{1}, Floors: []record.MixedFloor{{Floor: 3}, {Previous: 3, Floor: 5}}}
	closed := record.MixedSession{Principal: record.Principal{Subject: "u"}, Nonce: record.UUID{2}, Closed: &record.UUID{9}}
	r := &Recovered{below: &record.MixedChain{Sessions: []record.MixedSession{floors, closed}}}
	id := func(subject string, nonce byte, number uint64) record.RequestID {
		return record.RequestID{Session: sessionID(record.TxnSession{Principal: record.Principal{Subject: subject}, Nonce: record.UUID{nonce}}), Number: number}
	}
	for name, c := range map[string]struct {
		id   record.RequestID
		want bool
	}{
		"at the last floor":         {id("u", 1, 5), true},
		"behind it":                 {id("u", 1, 6), false},
		"of a closed session":       {id("u", 2, 100), true},
		"of another principal":      {id("v", 1, 1), false},
		"of a session behind start": {id("u", 3, 1), false},
	} {
		if got := r.retiredBelow(c.id); got != c.want {
			t.Errorf("%s: retired %v", name, got)
		}
	}
	if (&Recovered{}).retiredBelow(id("u", 1, 1)) {
		t.Error("retired without a start")
	}
}

// Whatever alive counts as a trace is listed, also of a node that the authority did not
// admit: a full replay refutes an old fence with it.
func TestTracesOfNodesThatWereNotAdmitted(t *testing.T) {
	a := newSyncWorld(scenarios[0].begin(t)).a
	node := record.UUID{0xee}
	own := record.OriginStream{Origin: node}
	named := grant{header: record.TxnSlot{OriginLaunch: record.Launch{Node: node}}}
	for name, c := range map[string]*lineage{
		"own frame":                   {streams: []record.OriginStream{own}},
		"a grant":                     {grants: map[record.NormalRef]grant{{Sequence: 1}: named}},
		"a grant of the ledger":       {ledger: []grant{named}},
		"its disk":                    {disks: []selection.Disk{{Node: node, Selected: 1}}},
		"an end on another disk":      {disks: []selection.Disk{{Node: a.Sequencer.Node, Ends: []selection.End{{Stream: own, Through: 1}}}}},
		"a statement of another disk": {disks: []selection.Disk{{Node: a.Sequencer.Node, Statements: []selection.Statement{{Stream: own, Through: 1}}}}},
	} {
		c.authority = a
		if !c.alive(node) || !slices.Contains(c.traces().Nodes, node) {
			t.Errorf("%s: alive %v, listed %v", name, c.alive(node), c.traces().Nodes)
		}
	}
	if none := (&lineage{authority: a, disks: []selection.Disk{{Node: node}}}); slices.Contains(none.traces().Nodes, node) {
		t.Error("an empty disk is no trace")
	}
}
