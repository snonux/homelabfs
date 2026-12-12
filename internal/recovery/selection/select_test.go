package selection

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

// A placement majority of O2's stream never replaces O2's report.
func TestPlacementMajorityNeverResolves(t *testing.T) {
	s := k1k3()
	s.in.Reports = s.in.Reports[:1]
	s.in.Excluded = []record.Launch{o2}
	s.source(replica(o2, o1, 12), replica(o2, o3, 12))
	wantBlock(t, Select(s.in), ReasonMissingReport, 0)
}

// Silence of an unreported origin never makes its grant NO_EFFECT.
func TestSilenceNeverResolves(t *testing.T) {
	s := k4()
	s.in.Reports = s.in.Reports[:1]
	s.in.Excluded = []record.Launch{o2}
	d := Select(s.in)
	wantBlock(t, d, ReasonMissingReport, 0)
	wantBlock(t, d, ReasonUnknownChoice, 4)
}

// An accepted equivalent replaces the report but never proves absence.
func TestEquivalentNeverProvesAbsence(t *testing.T) {
	s := k4()
	s.in.Reports = s.in.Reports[:1]
	s.in.Excluded = []record.Launch{o2}
	s.in.Equivalents = []Equivalent{{Missing: o2, IssuedThrough: 4, Proof: FrontierSealedLedger}}
	d := Select(s.in)
	wantBlock(t, d, ReasonUnknownChoice, 4)
	for _, b := range d.Blocks {
		if b.Reason == ReasonMissingReport {
			t.Fatalf("accepted equivalent still reported missing: %+v", b)
		}
	}
}

func TestFrontierBlocks(t *testing.T) {
	t.Run("unproven", func(t *testing.T) {
		s := k1k3()
		s.in.Frontier.Basis = FrontierUnproven
		wantBlock(t, Select(s.in), ReasonUnknownFrontier, 0)
	})
	t.Run("gap", func(t *testing.T) {
		s := k1k3()
		s.in.Grants = append(s.in.Grants[:1], s.in.Grants[2])
		wantBlock(t, Select(s.in), ReasonUnknownFrontier, 2)
	})
}

func TestContradictionsQuarantine(t *testing.T) {
	cases := map[string]struct {
		mutate func(*scenario)
		serial uint64
	}{
		"commit-and-decline": {func(s *scenario) { s.choose(2, o2, 13, false); s.source(holder(o2, 13)) }, 2},
		"two-grants-one-serial": {func(s *scenario) {
			g := s.in.Grants[1]
			g.Ref = refHash(nodeA, 2, record.NormalGrantKind, "other")
			s.in.Grants = append(s.in.Grants, g)
		}, 2},
		"same-position-other-bytes": {func(s *scenario) {
			s.in.Choices[0].Fragments = []record.NormalRef{refHash(o1, 9, record.NormalFragmentKind, "x"), ref(o1, 9, record.NormalFragmentKind)}
		}, 0},
		"report-above-frontier": {func(s *scenario) { s.closed(o3, 2, 7); s.in.Origins = append(s.in.Origins, o3) }, 0},
		"sealed-empty-with-choice": {func(s *scenario) {
			s.in.Reports = s.in.Reports[:1]
			s.closed(o2, 2, 3)
		}, 2},
		"choice-above-report": {func(s *scenario) {
			s.in.Reports = s.in.Reports[:1]
			s.closed(o2, 3, 1)
		}, 2},
		"selection-against-commit": {func(s *scenario) {
			s.in.Selections = []Selection{{Ref: ref(nodeA, 30, record.NormalSelectionKind), Grant: grantRef(2), Choice: s.in.Choices[1].Ref}}
		}, 2},
		"choice-from-other-creator": {func(s *scenario) { s.in.Choices[1].Ref = ref(o1, 12, record.NormalChoiceKind) }, 2},
		"predecessor-mismatch":      {func(s *scenario) { s.in.Grants[2].Predecessor = 1 }, 3},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			s := k1k3()
			tc.mutate(s)
			d := Select(s.in)
			wantBlock(t, d, ReasonContradiction, tc.serial)
			if !d.Quarantined() {
				t.Fatal("contradiction did not quarantine")
			}
		})
	}
}

// A report that names another reporter than its origin is a forwarded
// report; until RC02 defines that kind it proves nothing.
func TestForwardedCloseReportProvesNothing(t *testing.T) {
	s := k1k3()
	s.in.Reports = s.in.Reports[:1]
	s.in.Reports = append(s.in.Reports, CloseReport{record.OriginCloseReport{Origin: o2, Reporter: o3, State: 3, IssuedThrough: 3}})
	wantBlock(t, Select(s.in), ReasonMissingReport, 0)
}

func TestSealReportCloses(t *testing.T) {
	seal := func(state uint8, issued uint64, reports ...record.NormalRef) Report {
		return SealReport{record.LifetimeSeal{Old: o2, Successor: launch(0x22), State: state, IssuedThrough: issued, Reports: reports}}
	}
	cases := map[string]struct {
		report Report
		ready  bool
	}{
		"complete-with-report":    {seal(2, 3, ref(o2, 1, record.NormalLifetimeReportKind)), true},
		"complete-without-report": {seal(2, 3), false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			s := k1k3()
			s.in.Reports = []Report{s.in.Reports[0], tc.report}
			if d := Select(s.in); d.Ready() != tc.ready {
				t.Fatalf("ready = %v, want %v: %+v", d.Ready(), tc.ready, d.Blocks)
			}
		})
	}
	t.Run("empty", func(t *testing.T) {
		s := newScenario(o1, o2)
		s.in.Reports = []Report{seal(1, 0)}
		s.closed(o1, 2, 0)
		wantReady(t, Select(s.in))
	})
}

func TestBaseSkipsInstalledSlots(t *testing.T) {
	s := k1k3()
	s.in.Base = 1
	d := Select(s.in)
	wantReady(t, d)
	if len(d.Cut) != 2 || d.Cut[0].Serial != 2 {
		t.Fatalf("cut after base 1 = %+v", d.Cut)
	}
}

func TestSelectedProtectedSlotKeepsResultClass(t *testing.T) {
	s := k1k3()
	s.in.Selections = []Selection{{Ref: ref(nodeA, 30, record.NormalSelectionKind), Grant: grantRef(3), Choice: s.in.Choices[2].Ref, Commit: true}}
	s.in.Results = []Result{{Ref: ref(nodeA, 31, record.NormalResultKind), Grant: grantRef(3)}}
	sl := wantSlot(t, Select(s.in), 3, OutcomeCommit, BasisSelected)
	if sl.Class != recovery.ClassResult || !sl.Protected {
		t.Fatalf("selected slot = %+v", sl)
	}
}

func TestSelectionWithoutChoiceBytesBlocks(t *testing.T) {
	s := k1k3()
	s.in.Selections = []Selection{{Ref: ref(nodeA, 30, record.NormalSelectionKind), Grant: grantRef(3), Choice: ref(o1, 25, record.NormalChoiceKind), Commit: true}}
	wantBlock(t, Select(s.in), ReasonUnknownSource, 3)
}

func TestAdaptersKeepFields(t *testing.T) {
	pred := &record.SelectedRef{Slot: record.OrderedSlot{Serial: 4}}
	g := GrantOf(grantRef(5), record.NormalGrant{Slot: record.OrderedSlot{Serial: 5}, Predecessor: pred, OriginLaunch: o1})
	if g.Serial != 5 || g.Predecessor != 4 || g.Origin != o1 {
		t.Fatalf("GrantOf = %+v", g)
	}
	c := ChoiceOf(ref(o1, 3, record.NormalChoiceKind), record.OriginChoice{Grant: grantRef(5), Choice: 2})
	if c.Commit || c.Grant != grantRef(5) {
		t.Fatalf("ChoiceOf = %+v", c)
	}
	if sel := SelectionOf(ref(nodeA, 6, record.NormalSelectionKind), record.SlotSelection{Outcome: 1}); !sel.Commit {
		t.Fatal("SelectionOf lost COMMIT")
	}
	e := EquivalentOf(record.ReportEquivalent{Missing: o2, IssuedThrough: 7}, FrontierManifest)
	if e.Missing != o2 || e.IssuedThrough != 7 || e.Proof != FrontierManifest {
		t.Fatalf("EquivalentOf = %+v", e)
	}
}
