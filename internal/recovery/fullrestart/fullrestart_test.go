package fullrestart

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/evidence"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

var at = time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)

func coordinator(t *testing.T, f *fixture) *Coordinator {
	t.Helper()
	c, err := New(f.config())
	if err != nil {
		t.Fatal(err)
	}
	c.SetGuard(guard())
	return c
}

// boot cold-boots node n under its new launch and hands in its disk.
func boot(t *testing.T, c *Coordinator, f *fixture, n int) {
	t.Helper()
	if err := c.Boot(newLaunch(n)); err != nil {
		t.Fatal(err)
	}
	if err := c.Contribute(newLaunch(n), f.contrib[n]); err != nil {
		t.Fatal(err)
	}
}

func decodeReport(t *testing.T, s Status) admin.RecoveryEvidence {
	t.Helper()
	if s.Err != nil || s.Report == nil {
		t.Fatalf("status %s without a report: %v", s.State, s.Err)
	}
	v, err := admin.DecodeRecoveryEvidence(s.Report)
	if err != nil {
		t.Fatalf("report does not decode: %v", err)
	}
	if admin.RecoveryEvidenceDigest(s.Report) != s.ReportDigest {
		t.Fatal("report digest is not over the canonical bytes")
	}
	return v
}

func TestColdBootEveryNodeRecovering(t *testing.T) {
	f := newFixture(1, n0)
	c := coordinator(t, f)
	for n := range nodes {
		if p := c.Phase(nodeID(n)); p != PhaseDown {
			t.Fatalf("%s before boot: %s", names[n], p)
		}
	}
	for n := range nodes {
		boot(t, c, f, n)
		if p := c.Phase(nodeID(n)); p != PhaseRecovering {
			t.Fatalf("%s after cold boot: %s", names[n], p)
		}
	}
	// Selection hands over to MATERIALIZING; no node is ever declared
	// serving by the survey.
	if s := c.Evaluate(at); s.State != Selected {
		t.Fatalf("complete survey: %+v", s)
	}
	for n := range nodes {
		if p := c.Phase(nodeID(n)); p != PhaseRecovering {
			t.Fatalf("%s serving from the survey: %s", names[n], p)
		}
	}
	if err := c.Boot(oldLaunch(n1)); err == nil {
		t.Fatal("a predecessor launch booted again")
	}
	if err := c.Boot(record.Launch{Node: record.UUID{1}, Incarnation: record.UUID{2}}); err == nil {
		t.Fatal("a node outside S booted into the survey")
	}
	if err := c.Contribute(record.Launch{Node: nodeID(n1), Incarnation: record.UUID{9}}, Contribution{}); err == nil {
		t.Fatal("contribution from a launch that never booted")
	}
}

// TestPermutedRestartOrdersSelectOneCut is R09 steps 4-6 on two closures
// (A = N0 and A = N1) over all 24 restart orders of the four nodes.
func TestPermutedRestartOrdersSelectOneCut(t *testing.T) {
	for _, seq := range []int{n0, n1} {
		f := newFixture(byte(seq+1), seq)
		var want record.Hash
		for _, order := range permutations(nodes) {
			c := coordinator(t, f)
			for i, n := range order {
				boot(t, c, f, n)
				s := c.Evaluate(at)
				if i < nodes-1 {
					if s.State != Recovering || s.WaitReason != evidence.MissingReport {
						t.Fatalf("A=%s order %v after %d boots: %s %s", names[seq], order, i+1, s.State, s.WaitReason)
					}
					if v := decodeReport(t, s); v.State != admin.EvidenceRecovering || !v.UnknownOutcomes {
						t.Fatalf("partial survey report: %s unknown %v", v.State, v.UnknownOutcomes)
					}
					continue
				}
				if s.State != Selected || s.Report != nil {
					t.Fatalf("A=%s order %v complete: %+v", names[seq], order, s)
				}
				if want == (record.Hash{}) {
					want = s.Digest
				}
				if s.Digest != want {
					t.Fatalf("A=%s order %v selected another cut", names[seq], order)
				}
				wantCut(t, s.Decision)
			}
		}
	}
}

// wantCut checks the fixture's history: 1 and 2 committed, 3 and 4 NO_EFFECT.
func wantCut(t *testing.T, d selection.Decision) {
	t.Helper()
	want := []selection.Outcome{selection.OutcomeCommit, selection.OutcomeCommit, selection.OutcomeNoEffect, selection.OutcomeNoEffect}
	var got []selection.Outcome
	for _, s := range d.Cut {
		got = append(got, s.Outcome)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("cut outcomes %v, want %v", got, want)
	}
}

// TestDelayedOwnerBlocksThenResumes: the original A returns after the
// survey bound. Until then the closure is BLOCKED (missing-report); its
// return is gained evidence and the same cut is selected.
func TestDelayedOwnerBlocksThenResumes(t *testing.T) {
	f := newFixture(1, n0)
	ref := coordinator(t, f)
	for n := range nodes {
		boot(t, ref, f, n)
	}
	want := ref.Evaluate(at).Digest
	c := coordinator(t, f)
	for _, n := range []int{nw, n2, n1} {
		boot(t, c, f, n)
	}
	if s := c.Evaluate(at); s.State != Recovering {
		t.Fatalf("within the bound: %s", s.State)
	}
	c.Expire()
	s := c.Evaluate(at)
	v := decodeReport(t, s)
	if s.State != Blocked || v.WaitReason != "missing-report" || v.Issued[0].IssuedThrough != nil {
		t.Fatalf("delayed owner: %s %s %+v", s.State, v.WaitReason, v.Issued)
	}
	boot(t, c, f, n0)
	if s := c.Evaluate(at); s.State != Selected || s.Digest != want {
		t.Fatalf("after the owner returned: %+v", s)
	}
}

// TestRestoredGuardRegistryBlocks is R09 step 7.
func TestRestoredGuardRegistryBlocks(t *testing.T) {
	f := newFixture(1, n0)
	c := coordinator(t, f)
	g := guard()
	g.Continuous = false
	c.SetGuard(g)
	for n := range nodes {
		boot(t, c, f, n)
	}
	if s := c.Evaluate(at); s.State != Recovering || s.WaitReason != evidence.ExclusionUnproven {
		t.Fatalf("within the bound: %s %s", s.State, s.WaitReason)
	}
	c.Expire()
	s := c.Evaluate(at)
	v := decodeReport(t, s)
	if s.State != Blocked || v.WaitReason != "exclusion-unproven" || len(s.Unexcluded) != nodes {
		t.Fatalf("restored registry: %s %s unexcluded %v", s.State, v.WaitReason, s.Unexcluded)
	}
	for _, x := range v.Exclusions {
		if x.Route != "none" || x.Attestation != nil {
			t.Fatalf("exclusion from a restored registry: %+v", x)
		}
	}
	for _, o := range v.Origins {
		if o.Report != "COMPLETE" && o.Report != "SEALED_EMPTY" {
			t.Fatalf("reports present but origin %+v", o)
		}
	}
}

// TestOutsideOriginNeverReturns is R09 step 8.
func TestOutsideOriginNeverReturns(t *testing.T) {
	f := newFixture(1, n0)
	c := coordinator(t, f)
	for _, n := range []int{n0, n1, n2} {
		boot(t, c, f, n)
	}
	c.Expire()
	s := c.Evaluate(at)
	v := decodeReport(t, s)
	if s.State != Blocked || v.WaitReason != "missing-report" || !v.UnknownOutcomes || !slices.Equal(s.Missing, []record.Launch{oldLaunch(nw)}) {
		t.Fatalf("W missing: %s %s missing %v", s.State, v.WaitReason, s.Missing)
	}
	w := v.Origins[slices.IndexFunc(v.Origins, func(o admin.EvidenceOrigin) bool { return o.Launch.Node == nodeID(nw).String() })]
	if w.Report != "MISSING" || w.InReplicas {
		t.Fatalf("W entry %+v", w)
	}
	if v.Choices[0].Action != "WAIT" || v.Choices[1].Action != "RECOVER_SOURCE" || v.Choices[1].Launch.Incarnation != oldLaunch(nw).Incarnation.String() {
		t.Fatalf("choices %+v", v.Choices)
	}
	for _, ch := range v.Choices {
		if ch.Action == "ACCEPT_LOSS" {
			t.Fatal("RC16 never offers accept-loss")
		}
	}
}

// TestEquivalentForOutsideOriginStillNeedsItsChoice: an accepted
// equivalent replaces W's report but never proves its slots' absence, so
// W's durable COMMIT cannot be skipped by the first nodes up.
func TestEquivalentForOutsideOriginStillNeedsItsChoice(t *testing.T) {
	f := newFixture(1, n0)
	c := coordinator(t, f)
	for _, n := range []int{n0, n1, n2} {
		boot(t, c, f, n)
	}
	eq := f.contrib[n0]
	eq.Equivalents = []selection.Equivalent{{Missing: oldLaunch(nw), IssuedThrough: 4, Proof: selection.FrontierSealedLedger}}
	if err := c.Contribute(newLaunch(n0), eq); err != nil {
		t.Fatal(err)
	}
	c.Expire()
	s := c.Evaluate(at)
	v := decodeReport(t, s)
	if s.State != Blocked || s.WaitReason != evidence.UncertainResult || len(s.Missing) != 0 {
		t.Fatalf("equivalent for W: %s %s missing %v", s.State, s.WaitReason, s.Missing)
	}
	if len(v.Slots) == 0 || v.Slots[0].Serial != "2" || v.Slots[0].Class != "unknown" || v.Slots[0].Grant == nil {
		t.Fatalf("slots %+v", v.Slots)
	}
	if w := v.Origins[3]; w.Report != "EQUIVALENT" {
		t.Fatalf("W entry %+v", w)
	}
}

// TestFirstTwoUpAndLongestStreamNeverSelect: A with the node holding the
// largest sequence (and any other two) never selects without the rest.
func TestFirstTwoUpAndLongestStreamNeverSelect(t *testing.T) {
	f := newFixture(1, n0)
	for _, pair := range [][2]int{{n0, nw}, {n0, n1}, {n1, n2}, {nw, n2}} {
		c := coordinator(t, f)
		boot(t, c, f, pair[0])
		boot(t, c, f, pair[1])
		c.Expire()
		if s := c.Evaluate(at); s.State == Selected || len(s.Decision.Cut) != 0 {
			t.Fatalf("first two up %v selected: %+v", pair, s)
		}
	}
}

func TestContradictionBlocksImmediately(t *testing.T) {
	f := newFixture(1, n0)
	c := coordinator(t, f)
	for n := range nodes {
		boot(t, c, f, n)
	}
	// A second, different grant for serial 2.
	bad := f.contrib[nw]
	bad.Grants = []selection.Grant{{Ref: ref(1, n0, 9, record.NormalGrantKind), Serial: 2, Predecessor: 1, Origin: oldLaunch(nw)}}
	if err := c.Contribute(newLaunch(nw), bad); err != nil {
		t.Fatal(err)
	}
	s := c.Evaluate(at)
	if s.State != Blocked || s.WaitReason != evidence.Contradiction {
		t.Fatalf("contradiction within the bound: %s %s", s.State, s.WaitReason)
	}
}

func TestExclusionRoutes(t *testing.T) {
	l := oldLaunch(n1)
	rec := GuardLaunch{Launch: l, HostBoot: oldBoot}
	base := Guard{Continuous: true, OnlyPath: true, CurrentBoot: newBoot, Launches: []GuardLaunch{rec}}
	type tc struct {
		enrolled bool
		guard    func(*Guard)
		proofs   []Proof
		want     evidence.Route
	}
	stop := Proof{Launch: l, Route: evidence.NativeVMStop, Attestation: record.Hash{5}}
	life := Proof{Launch: l, Route: evidence.LifetimeExclusion, Attestation: record.Hash{6}, CacheDomainsCovered: true}
	cases := map[string]tc{
		"host boot succession":   {true, nil, nil, evidence.HostBootSuccession},
		"restored registry":      {true, func(g *Guard) { g.Continuous = false }, nil, evidence.RouteNone},
		"second launch path":     {true, func(g *Guard) { g.OnlyPath = false }, nil, evidence.RouteNone},
		"unknown current boot":   {true, func(g *Guard) { g.CurrentBoot = record.UUID{} }, nil, evidence.RouteNone},
		"unknown launch boot":    {true, func(g *Guard) { g.Launches[0].HostBoot = record.UUID{} }, nil, evidence.RouteNone},
		"same boot":              {true, func(g *Guard) { g.CurrentBoot = oldBoot }, nil, evidence.RouteNone},
		"same boot, stop seen":   {true, func(g *Guard) { g.CurrentBoot = oldBoot; g.Launches[0].Ended = true }, nil, evidence.GuardRecordedStop},
		"no guard record":        {true, func(g *Guard) { g.Launches = nil }, nil, evidence.RouteNone},
		"not enrolled":           {false, nil, nil, evidence.RouteNone},
		"fence stop":             {true, func(g *Guard) { g.Launches = nil }, []Proof{stop}, evidence.NativeVMStop},
		"fence stop unenrolled":  {false, nil, []Proof{stop}, evidence.RouteNone},
		"lifetime exclusion":     {false, nil, []Proof{life}, evidence.LifetimeExclusion},
		"lifetime, cache open":   {false, nil, []Proof{{Launch: l, Route: evidence.LifetimeExclusion, Attestation: record.Hash{6}}}, evidence.RouteNone},
		"proof for another node": {true, func(g *Guard) { g.Launches = nil }, []Proof{{Launch: oldLaunch(n2), Route: evidence.NativeVMStop}}, evidence.RouteNone},
		"reported reboot":        {true, func(g *Guard) { g.Launches = nil }, []Proof{{Launch: l, Route: evidence.RouteNone}}, evidence.RouteNone},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			g := base
			g.Launches = slices.Clone(base.Launches)
			if c.guard != nil {
				c.guard(&g)
			}
			x := Exclude(l, c.enrolled, &g, c.proofs)
			if x.Route != c.want || (c.want == evidence.RouteNone) != (x.Attestation == nil) {
				t.Fatalf("route %s attestation %v, want %s", x.Route, x.Attestation, c.want)
			}
		})
	}
	if x := Exclude(l, true, nil, nil); x.Route != evidence.RouteNone {
		t.Fatalf("no broker view: %s", x.Route)
	}
}

func TestNewRejectsIncompleteMembership(t *testing.T) {
	f := newFixture(1, n0)
	cfg := f.config()
	cfg.Predecessors[0].Launches = cfg.Predecessors[0].Launches[:3]
	if _, err := New(cfg); err == nil {
		t.Fatal("an S member without a launch was accepted")
	}
	cfg = f.config()
	cfg.Predecessors[0].Launches = append(cfg.Predecessors[0].Launches, record.Launch{Node: record.UUID{7}, Incarnation: record.UUID{7}})
	if _, err := New(cfg); err == nil {
		t.Fatal("a launch outside S was accepted")
	}
	if _, err := New(Config{Observer: observer}); err == nil {
		t.Fatal("no predecessor accepted")
	}
}

func ExampleCoordinator() {
	f := newFixture(1, n0)
	c, _ := New(f.config())
	c.SetGuard(guard())
	for n := range nodes {
		_ = c.Boot(newLaunch(n))
		_ = c.Contribute(newLaunch(n), f.contrib[n])
	}
	fmt.Println(c.Evaluate(at).State)
	// Output: SELECTED
}
