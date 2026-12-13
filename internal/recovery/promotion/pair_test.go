package promotion

import (
	"context"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

func wantPair(t *testing.T, p Pair, a, b record.Launch) {
	t.Helper()
	if !p.Ready() || p.A != a || p.B != b {
		t.Fatalf("pair %+v, want A' %v B' %v", p, a.Node[0], b.Node[0])
	}
}

func wantHold(t *testing.T, p Pair, h transition.Hold, reason string) {
	t.Helper()
	if p.Ready() || p.Hold != h || p.Reason != reason || p.A != (record.Launch{}) || p.B != (record.Launch{}) {
		t.Fatalf("pair %+v, want %v(%s) and no member", p, h, reason)
	}
}

// A crashed: the former B with intact RAM is A' even though C has longer
// coverage; B' is C. D is outside R and never eligible.
func TestChooseFormerBWithRAMFirst(t *testing.T) {
	b := ready(nodeB, 3)
	b.RAMIntact = true
	in := PairInput{Members: members(), Replaced: nodeA.Node, FormerA: nodeA.Node, FormerB: nodeB.Node,
		Candidates: []Candidate{ready(nodeD, 99), ready(nodeC, 7), b}}
	wantPair(t, Choose(in), nodeB, nodeC)
	if got := Choose(in).Candidates(); len(got) != 2 || got[0] != nodeB.Node || got[1] != nodeC.Node {
		t.Fatalf("candidates %v", got)
	}
}

// Without intact RAM the former B ranks by coverage like everyone else.
func TestChooseLongestCoverageThenSmallestUUID(t *testing.T) {
	in := PairInput{Members: members(), Replaced: nodeA.Node, FormerA: nodeA.Node, FormerB: nodeB.Node,
		Candidates: []Candidate{ready(nodeB, 3), ready(nodeC, 7)}}
	wantPair(t, Choose(in), nodeC, nodeB)
	in.Candidates = []Candidate{ready(nodeC, 5), ready(nodeB, 5)}
	wantPair(t, Choose(in), nodeB, nodeC)
}

// Coverage compares per member volume, in volume UUID order, never summed.
func TestChooseCoverageIsPerVolumeInVolumeOrder(t *testing.T) {
	ms := []Member{{Volume: vol2, Replicas: []record.UUID{nodeB.Node, nodeC.Node, nodeD.Node}},
		{Volume: vol1, Replicas: []record.UUID{nodeB.Node, nodeC.Node, nodeD.Node}}}
	b, c := ready(nodeB, 9), ready(nodeC, 9)
	b.Coverage[vol2], c.Coverage[vol2] = 1, 50
	in := PairInput{Members: ms, Candidates: []Candidate{b, c}}
	wantPair(t, Choose(in), nodeC, nodeB) // tie on vol1, vol2 decides
	c.Coverage[vol1] = 8
	wantPair(t, Choose(in), nodeB, nodeC) // vol1 decides first, whatever vol2 says
}

// R04: an explicit preference wins A' among eligible nodes; the ranking
// still picks B'.
func TestChoosePreferenceWins(t *testing.T) {
	b := ready(nodeB, 7)
	b.RAMIntact = true
	pref := nodeC.Node
	in := PairInput{Members: members(), Replaced: nodeA.Node, FormerA: nodeA.Node, FormerB: nodeB.Node, Preferred: &pref,
		Candidates: []Candidate{b, ready(nodeC, 0)}}
	wantPair(t, Choose(in), nodeC, nodeB)
}

// An unknown or ineligible preferred node is refused, never substituted.
func TestChoosePreferenceRefused(t *testing.T) {
	notReady := ready(nodeC, 0)
	notReady.Ready = false
	for name, tc := range map[string]struct {
		pref  record.UUID
		cands []Candidate
	}{
		"outside R":    {nodeD.Node, []Candidate{ready(nodeB, 1), ready(nodeC, 1), ready(nodeD, 1)}},
		"unknown":      {nodeE.Node, []Candidate{ready(nodeB, 1), ready(nodeC, 1)}},
		"replaced":     {nodeA.Node, []Candidate{ready(relaunch(nodeA), 1), ready(nodeB, 1), ready(nodeC, 1)}},
		"not ready":    {nodeC.Node, []Candidate{ready(nodeB, 1), notReady}},
		"no B' for it": {nodeC.Node, []Candidate{ready(nodeC, 1)}},
	} {
		t.Run(name, func(t *testing.T) {
			pref := tc.pref
			in := PairInput{Members: members(), Replaced: nodeA.Node, FormerA: nodeA.Node, FormerB: nodeB.Node, Preferred: &pref, Candidates: tc.cands}
			p := Choose(in)
			if name == "no B' for it" {
				wantHold(t, p, transition.Waiting, ReasonPartner)
				return
			}
			wantHold(t, p, transition.NeedsOperator, ReasonPreference)
		})
	}
}

// Every eligibility condition removes a candidate on its own.
func TestChooseEligibility(t *testing.T) {
	for name, spoil := range map[string]func(*Candidate){
		"not admitted": func(c *Candidate) { c.Admitted = false },
		"not alive":    func(c *Candidate) { c.Alive = false },
		"not ready":    func(c *Candidate) { c.Ready = false },
		"unverified":   func(c *Candidate) { c.Verified = false },
		"lineage":      func(c *Candidate) { c.Lineage = false },
		"no reserve":   func(c *Candidate) { c.Reserved = false },
		"unclassified": func(c *Candidate) { c.Returning = true },
		"zero launch":  func(c *Candidate) { c.Launch.Incarnation = record.UUID{} },
	} {
		t.Run(name, func(t *testing.T) {
			c := ready(nodeC, 9)
			spoil(&c)
			in := PairInput{Members: members(), Replaced: nodeA.Node, FormerA: nodeA.Node, Candidates: []Candidate{ready(nodeB, 1), c}}
			wantHold(t, Choose(in), transition.Waiting, ReasonPartner)
		})
	}
}

// A node must be in R of every member, not just one.
func TestChooseNeedsEveryMembersR(t *testing.T) {
	ms := append(members(), Member{Volume: vol2, Replicas: []record.UUID{nodeB.Node, nodeD.Node}})
	in := PairInput{Members: ms, Candidates: []Candidate{ready(nodeB, 1), ready(nodeC, 9), ready(nodeD, 9)}}
	wantHold(t, Choose(in), transition.Waiting, ReasonPartner)
	in.Members = members()
	wantPair(t, Choose(in), nodeC, nodeB)
}

// The replaced node, back in a classified recovery-only launch, may be B'
// only; so may a returning former A. Unclassified, it is nothing.
func TestChooseReplacedAndFormerAAreBOnly(t *testing.T) {
	back := ready(relaunch(nodeA), 99)
	back.Returning, back.Classified = true, true
	in := PairInput{Members: members(), Replaced: nodeA.Node, FormerA: nodeA.Node, Candidates: []Candidate{back, ready(nodeC, 1)}}
	wantPair(t, Choose(in), nodeC, relaunch(nodeA))
	back.Classified = false
	in.Candidates = []Candidate{back, ready(nodeC, 1)}
	wantHold(t, Choose(in), transition.Waiting, ReasonPartner)
	// A COLD attempt has no replaced node; the former A is still B' only.
	back.Classified = true
	in = PairInput{Members: members(), FormerA: nodeA.Node, Candidates: []Candidate{back, ready(nodeB, 1)}}
	wantPair(t, Choose(in), nodeB, relaunch(nodeA))
}

func TestChooseNoCandidates(t *testing.T) {
	wantHold(t, Choose(PairInput{Members: members()}), transition.Waiting, ReasonPair)
	wantHold(t, Choose(PairInput{Members: members(), Candidates: []Candidate{ready(nodeB, 1)}}), transition.Waiting, ReasonPartner)
	wantHold(t, Choose(PairInput{Candidates: []Candidate{ready(nodeB, 1), ready(nodeC, 1)}}), transition.Waiting, ReasonPair)
}

// Two answers for one node are ambiguous: neither counts.
func TestChooseDuplicateNodeIsIneligible(t *testing.T) {
	in := PairInput{Members: members(), Candidates: []Candidate{ready(nodeB, 1), ready(nodeC, 5), ready(relaunch(nodeC), 6)}}
	wantHold(t, Choose(in), transition.Waiting, ReasonPartner)
}

// PARTNER: A' is the continuous A, B' is ranked without A and the revoked
// launch. A new launch of the old B's node is eligible once classified.
func TestChoosePartnerProfile(t *testing.T) {
	a := nodeA
	newB := ready(relaunch(nodeB), 50)
	newB.Returning, newB.Classified = true, true
	oldB := ready(nodeB, 99)
	in := PairInput{Members: members(), Sequencer: &a, Revoked: []record.Launch{nodeB}, Replaced: nodeB.Node, FormerA: nodeA.Node, FormerB: nodeB.Node,
		Candidates: []Candidate{ready(nodeA, 99), oldB, ready(nodeC, 10)}}
	wantPair(t, Choose(in), nodeA, nodeC)
	in.Candidates = []Candidate{ready(nodeA, 99), newB, ready(nodeC, 10)}
	wantPair(t, Choose(in), nodeA, relaunch(nodeB))
	in.Candidates = []Candidate{ready(nodeA, 99), oldB}
	wantHold(t, Choose(in), transition.Waiting, ReasonPartner)
}

// PARTNER with A gone or in another launch is not a partner profile.
func TestChoosePartnerNeedsTheSameA(t *testing.T) {
	a := nodeA
	in := PairInput{Members: members(), Sequencer: &a, Revoked: []record.Launch{nodeB}, Candidates: []Candidate{ready(relaunch(nodeA), 9), ready(nodeC, 1)}}
	wantHold(t, Choose(in), transition.NeedsOperator, ReasonSequencer)
	in.Candidates = []Candidate{ready(nodeC, 1)}
	wantHold(t, Choose(in), transition.NeedsOperator, ReasonSequencer)
}

// Pair.Candidates is the M1 ranking: the real RC12 M1 picks exactly the pair.
func TestCandidatesDriveMaterializeM1(t *testing.T) {
	b := ready(nodeB, 3)
	b.RAMIntact = true
	p := Choose(PairInput{Members: members(), Replaced: nodeA.Node, FormerB: nodeB.Node, Candidates: []Candidate{ready(nodeC, 7), b}})
	nodes := statusNodes{nodeB.Node: nodeB, nodeC.Node: nodeC}
	m, err := transition.NewMaterialize(transition.MaterializeConfig{Log: emptyLog{}, Nodes: nodes, Graphs: noGraph{}, Candidates: p.Candidates()})
	if err != nil {
		t.Fatal(err)
	}
	st, _ := transition.StepByCode(81)
	out, err := m.Perform(context.Background(), transition.Request{Step: st})
	if err != nil || out.Hold != transition.Running || len(out.Evidence) != 2 {
		t.Fatalf("M1: %v %+v", err, out)
	}
	if ok, err := m.Verify(context.Background(), transition.Request{Step: st}, out.Evidence); !ok || err != nil {
		t.Fatalf("M1 verify: %v %v", ok, err)
	}
	locs := [][]byte{out.Evidence[0].Locator, out.Evidence[1].Locator}
	if !containsLaunch(locs, nodeB) || !containsLaunch(locs, nodeC) {
		t.Fatalf("M1 evidence %+v does not name B and C", out.Evidence)
	}
}

func containsLaunch(locs [][]byte, l record.Launch) bool {
	want := append(l.Node[:], l.Incarnation[:]...)
	for _, loc := range locs {
		if string(loc) == string(want) {
			return true
		}
	}
	return false
}

type emptyLog struct{}

func (emptyLog) Records() []transition.Record { return nil }

type noGraph struct{}

func (noGraph) Graph(context.Context, record.UUID) (transition.Graph, error) {
	return transition.Graph{}, nil
}

type statusNodes map[record.UUID]record.Launch

func (s statusNodes) Status(_ context.Context, node record.UUID) (transition.NodeStatus, error) {
	var disk record.UUID
	disk[0] = 0xD
	return transition.NodeStatus{Launch: s[node], Disk: disk, Ready: true}, nil
}

func (statusNodes) Write(context.Context, transition.Key, record.Launch, transition.Graph) (transition.Receipt, error) {
	return transition.Receipt{}, nil
}

func (statusNodes) Receipt(context.Context, transition.Key, record.Launch) (transition.Receipt, bool, error) {
	return transition.Receipt{}, false, nil
}

func (statusNodes) View(context.Context, transition.Key, record.Launch) (record.Hash, error) {
	return record.Hash{}, nil
}
