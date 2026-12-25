package selection

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

// The worked source-coverage checks of docs/spec/Takeover.md:143-153. Rows
// 8 (cooperative handoff) and 9 (backup/GC) do not reach SELECTING: handoff
// transfers a live projection (kz3) and backup is a trim/pin rule (8r3).

// Row 1: K3 maps in order to O1:10, O2:12, O1:20 with both dependencies.
func TestScheduleK1ChainSelectsAllThreeSlots(t *testing.T) {
	d := Select(k1k3().in)
	wantReady(t, d)
	if len(d.Cut) != 3 || d.Cut[0].Serial != 1 || d.Cut[1].Serial != 2 || d.Cut[2].Serial != 3 {
		t.Fatalf("cut not ordered 1..3: %+v", d.Cut)
	}
	k3 := wantSlot(t, d, 3, OutcomeCommit, BasisCommit)
	holders := map[record.UUID]bool{}
	for _, c := range k3.Sources {
		holders[c.Stream.Origin] = true
	}
	if !holders[o1.Node] || !holders[o2.Node] {
		t.Fatalf("K3 sources miss an origin dependency: %+v", k3.Sources)
	}
}

// Row 1: O1:20 alone cannot recover K3, though it is the largest position.
func TestScheduleK1LargestPositionAloneBlocks(t *testing.T) {
	s := k1k3()
	s.in.Sources = []record.SourceCoverage{holder(o1, 20)}
	d := Select(s.in)
	wantBlock(t, d, ReasonUnknownSource, 2)
	wantBlock(t, d, ReasonUnknownDependency, 3)
}

// Row 2: A lost RAM; closed reports and the frontier survive. The old apply
// maximum (a selection of K1 only) does not end the recovered cut.
func TestScheduleALosesRAMRecoversExactChain(t *testing.T) {
	s := k1k3()
	s.in.Frontier.Basis = FrontierSurvey
	choice := s.in.Choices[0].Ref
	s.in.Selections = []Selection{{Ref: ref(nodeA, 30, record.NormalSelectionKind), Grant: grantRef(1), Choice: choice, Commit: true}}
	d := Select(s.in)
	wantReady(t, d)
	wantSlot(t, d, 1, OutcomeCommit, BasisSelected)
	for _, k := range []uint64{2, 3} {
		if sl := wantSlot(t, d, k, OutcomeCommit, BasisCommit); sl.Class != recovery.ClassPending || sl.Protected {
			t.Fatalf("slot %d class %s protected %v, want pending and unprotected", k, sl.Class, sl.Protected)
		}
	}
}

// o2DeadWithArchive is row 3: O2 is permanently dead and excluded; an
// archive holds its exact fragment and A's sealed ledger proves the frontier.
func o2DeadWithArchive(proof FrontierBasis) *scenario {
	s := k1k3()
	s.in.Reports = s.in.Reports[:1]
	s.in.Sources = []record.SourceCoverage{holder(o1, 20)}
	s.in.Excluded = []record.Launch{o2}
	s.in.Equivalents = []Equivalent{{Missing: o2, IssuedThrough: 3, Proof: proof,
		Sources: []record.SourceCoverage{replica(o2, nodeA, 12)}}}
	return s
}

func TestScheduleDeadOriginReplacedByVerifiedEquivalent(t *testing.T) {
	d := Select(o2DeadWithArchive(FrontierSealedLedger).in)
	wantReady(t, d)
	wantSlot(t, d, 2, OutcomeCommit, BasisCommit)
}

// Row 3: an archive with only its payload, or a known selected maximum, has
// no frontier proof and is insufficient.
func TestScheduleArchiveWithoutFrontierProofBlocks(t *testing.T) {
	d := Select(o2DeadWithArchive(FrontierUnproven).in)
	wantBlock(t, d, ReasonMissingReport, 0)
}

func TestScheduleEquivalentNeedsPositiveExclusion(t *testing.T) {
	s := o2DeadWithArchive(FrontierSealedLedger)
	s.in.Excluded = nil
	wantBlock(t, Select(s.in), ReasonMissingReport, 0)
}

// k4 extends the chain with O2's grant K4.
func k4() *scenario {
	s := k1k3()
	s.grant(o2)
	s.in.Reports = nil
	s.closed(o1, 3, 4)
	s.closed(o2, 3, 4)
	s.disks(nodeA, o1, o2)
	return s
}

// Row 4: K4's report is missing and the only manifest ends at selected K3.
// All domains are fenced, yet nothing proves K4's frontier/choice.
func TestScheduleK4MissingReportBlocks(t *testing.T) {
	t.Run("selected-maximum-is-no-frontier", func(t *testing.T) {
		s := k4()
		s.in.Reports = s.in.Reports[:1]
		s.in.Excluded = []record.Launch{o1, o2}
		s.in.Frontier.Basis = FrontierUnproven
		d := Select(s.in)
		wantBlock(t, d, ReasonUnknownFrontier, 0)
		if d.Quarantined() {
			t.Fatal("a missing report quarantined the closure")
		}
	})
	t.Run("manifest-equivalent-ends-at-K3", func(t *testing.T) {
		s := k4()
		s.in.Reports = s.in.Reports[:1]
		s.in.Excluded = []record.Launch{o1, o2}
		s.in.Equivalents = []Equivalent{{Missing: o2, IssuedThrough: 3, Proof: FrontierManifest}}
		d := Select(s.in)
		wantBlock(t, d, ReasonMissingReport, 0)
		wantBlock(t, d, ReasonUnknownChoice, 4)
	})
}

// Row 5: K4 has no durable choice; a sealed DECLINE or a complete survey
// selects NO_EFFECT; an incomplete scan does not.
func TestScheduleK4StagedResolution(t *testing.T) {
	t.Run("sealed-decline", func(t *testing.T) {
		s := k4()
		s.choose(4, o2, 14, false)
		s.source(holder(o2, 14))
		s.disks(nodeA, o1, o2)
		sl := wantSlot(t, Select(s.in), 4, OutcomeNoEffect, BasisDecline)
		if sl.Class != recovery.ClassDecline || sl.Choice == nil {
			t.Fatalf("decline slot = %+v", sl)
		}
	})
	t.Run("complete-survey-proves-no-choice", func(t *testing.T) {
		sl := wantSlot(t, Select(k4().in), 4, OutcomeNoEffect, BasisClosedAbsence)
		if sl.Class != recovery.ClassStaged {
			t.Fatalf("closed absence class = %s", sl.Class)
		}
	})
	t.Run("incomplete-scan-blocks", func(t *testing.T) {
		s := k4()
		s.in.Reports = s.in.Reports[:1]
		s.closed(o2, 1, 4)
		d := Select(s.in)
		wantBlock(t, d, ReasonMissingReport, 0)
		wantBlock(t, d, ReasonUnknownChoice, 4)
	})
}

// Row 6: K4's exact COMMIT survives, its certificate/result receipt was
// lost: adopt the COMMIT with its fixed grant result.
func TestScheduleK4CommitAdoptedWithoutCertificate(t *testing.T) {
	s := k4()
	s.choose(4, o2, 14, true)
	s.source(holder(o2, 14))
	s.disks(nodeA, o1, o2)
	sl := wantSlot(t, Select(s.in), 4, OutcomeCommit, BasisCommit)
	if sl.Class != recovery.ClassPending || sl.Protected {
		t.Fatalf("adopted slot = %+v", sl)
	}
}

// Row 7: A's RAM and O2's unique disk are lost; B and C hold only K1.
// Fencing, two placement disks and a new epoch cannot reconstruct O2:12.
func TestScheduleLostUniqueSourceBlocks(t *testing.T) {
	s := k1k3()
	s.in.Reports = s.in.Reports[:1]
	s.in.Frontier.Basis = FrontierUnproven
	s.in.Excluded = []record.Launch{o1, o2}
	s.in.Sources = []record.SourceCoverage{replica(o1, o2, 10), replica(o1, o3, 10)}
	d := Select(s.in)
	wantBlock(t, d, ReasonUnknownFrontier, 0)
	wantBlock(t, d, ReasonMissingReport, 0)
}
