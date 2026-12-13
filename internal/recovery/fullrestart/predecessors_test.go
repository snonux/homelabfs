package fullrestart

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/evidence"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// withOlder adds an older predecessor authority of the same closure
// (Takeover.md RC04 "Full-cluster restart" step 2) built by mutate.
func withOlder(t *testing.T, f *fixture, mutate func(*record.NormalAuthority)) *Coordinator {
	t.Helper()
	cfg := f.config()
	older := f.auth
	older.RegistryRevision = 2
	mutate(&older)
	cfg.Predecessors = append(cfg.Predecessors, Predecessor{Authority: older, Launches: cfg.Predecessors[0].Launches})
	c, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	c.SetGuard(guard())
	return c
}

// surveyWithEquivalentW boots N0..N2 and replaces W's report by an
// accepted equivalent: the survey is complete, selection still blocks.
func surveyWithEquivalentW(t *testing.T, c *Coordinator, f *fixture) Status {
	t.Helper()
	for _, n := range []int{n0, n1, n2} {
		boot(t, c, f, n)
	}
	eq := f.contrib[n0]
	eq.Equivalents = []selection.Equivalent{{Missing: oldLaunch(nw), IssuedThrough: 4, Proof: selection.FrontierSealedLedger}}
	if err := c.Contribute(newLaunch(n0), eq); err != nil {
		t.Fatal(err)
	}
	return c.Evaluate(at)
}

// An older authority sharing the volume and the sequencer launch gives one
// selected and one issued entry, and the closure stays RECOVERING with a
// report inside the survey bound.
func TestTwoPredecessorsSharingVolumeAndSequencer(t *testing.T) {
	f := newFixture(1, n0)
	c := withOlder(t, f, func(*record.NormalAuthority) {})
	s := surveyWithEquivalentW(t, c, f)
	if s.State != Recovering || s.WaitReason != evidence.UncertainResult {
		t.Fatalf("two predecessors: %s %s err %v", s.State, s.WaitReason, s.Err)
	}
	v := decodeReport(t, s)
	if len(v.Authorities) != 2 || len(v.Selected) != 1 || len(v.Issued) != 1 {
		t.Fatalf("authorities %d selected %d issued %d", len(v.Authorities), len(v.Selected), len(v.Issued))
	}
	if v.Issued[0].IssuedThrough == nil || *v.Issued[0].IssuedThrough != "4" {
		t.Fatalf("issued %+v", v.Issued)
	}
}

// An older authority with another volume and another sequencer launch: the
// frontier proven by N0's ledger is attributed to N0's sequencer launch
// only; the older sequencer's issued frontier stays unknown.
func TestTwoPredecessorsFrontierOnlyForItsSequencer(t *testing.T) {
	f := newFixture(1, n0)
	c := withOlder(t, f, func(a *record.NormalAuthority) {
		a.Volumes = []record.NormalVolume{a.Volumes[0]}
		a.Volumes[0].Volume = record.UUID{0: 0x0F, 15: 0x77}
		a.Sequencer, a.OwnerPartner = oldLaunch(n1), oldLaunch(n2)
	})
	s := surveyWithEquivalentW(t, c, f)
	if s.State != Recovering || s.Err != nil {
		t.Fatalf("two predecessors: %s err %v", s.State, s.Err)
	}
	v := decodeReport(t, s)
	if len(v.Selected) != 2 || len(v.Issued) != 2 {
		t.Fatalf("selected %d issued %d", len(v.Selected), len(v.Issued))
	}
	for _, i := range v.Issued {
		switch i.Sequencer.Node {
		case nodeID(n0).String():
			if i.IssuedThrough == nil || *i.IssuedThrough != "4" || i.Continuous == nil || !*i.Continuous {
				t.Fatalf("N0's ledger frontier not attributed: %+v", i)
			}
		case nodeID(n1).String():
			if i.IssuedThrough != nil || i.Continuous != nil {
				t.Fatalf("older sequencer claims a frontier its ledger never proved: %+v", i)
			}
		default:
			t.Fatalf("unexpected sequencer %+v", i)
		}
	}
}

// An UNKNOWN close report proves nothing: the launch stays missing.
func TestUnknownCloseReportCountsMissing(t *testing.T) {
	f := newFixture(1, n0)
	c := coordinator(t, f)
	for _, n := range []int{n0, n1, n2} {
		boot(t, c, f, n)
	}
	if err := c.Boot(newLaunch(nw)); err != nil {
		t.Fatal(err)
	}
	unknown := Contribution{Reports: []selection.Report{selection.CloseReport{OriginCloseReport: record.OriginCloseReport{Origin: oldLaunch(nw), Reporter: oldLaunch(nw), State: 1}}}}
	if err := c.Contribute(newLaunch(nw), unknown); err != nil {
		t.Fatal(err)
	}
	s := c.Evaluate(at)
	v := decodeReport(t, s)
	if s.State != Recovering || len(s.Missing) != 1 || s.Missing[0] != oldLaunch(nw) || v.Origins[3].Report != "UNKNOWN" || !v.UnknownOutcomes {
		t.Fatalf("UNKNOWN report: %s missing %v origin %+v", s.State, s.Missing, v.Origins[3])
	}
}

// Two contributions with proven frontiers: the highest one is used, so a
// lower stale frontier cannot cut off issued grants.
func TestHighestProvenFrontierWins(t *testing.T) {
	f := newFixture(1, n0)
	c := coordinator(t, f)
	for n := range nodes {
		boot(t, c, f, n)
	}
	low := f.contrib[n1]
	low.Ledger, low.Frontier = oldLaunch(n1), &selection.Frontier{Through: 2, Basis: selection.FrontierSealedLedger}
	if err := c.Contribute(newLaunch(n1), low); err != nil {
		t.Fatal(err)
	}
	if s := c.Evaluate(at); s.State != Selected || len(s.Decision.Cut) != 4 {
		t.Fatalf("highest frontier: %+v", s)
	}
}

// A node that boots again under a newer launch drops its earlier launch's
// contribution: only the current launch's disk counts.
func TestRebootDropsStaleContribution(t *testing.T) {
	f := newFixture(1, n0)
	c := coordinator(t, f)
	for n := range nodes {
		boot(t, c, f, n)
	}
	newer := record.Launch{Node: nodeID(nw), Incarnation: record.UUID{0: 0x03, 15: byte(nw + 1)}}
	if err := c.Boot(newer); err != nil {
		t.Fatal(err)
	}
	s := c.Evaluate(at)
	if s.State != Recovering || len(s.Missing) != 1 || s.Missing[0] != oldLaunch(nw) {
		t.Fatalf("stale contribution kept: %s missing %v", s.State, s.Missing)
	}
	if err := c.Contribute(newLaunch(nw), f.contrib[nw]); err == nil {
		t.Fatal("the superseded launch still contributes")
	}
}
