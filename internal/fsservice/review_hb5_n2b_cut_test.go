package fsservice

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
)

// C's journal has a retired slot (certificate 2), and in the cut (certificate 9) it
// ends in a sync or in a report. The cut lists slots of other nodes alone. A's seal
// for the end of that writer can lie before certificate 9, as C's report of its
// return can come after the cut. So the search must start at certificate 2.
func TestReviewHb5N2bSearchBehindASyncStartsAtTheRetiredSlot(t *testing.T) {
	for name, kind := range map[string]uint16{"result": kindResult, "sync": record.NormalBarrierKind, "report": record.NormalLifetimeReportKind} {
		last := lifetimeRef(3, 1, 1, 7, kind)
		cert := lifetimeRef(1, 1, 1, 2, record.NormalSelectionKind)
		pos, err := cutPositions(lifetimeCut(last), func(visit func(logicalview.Claim) error) error {
			return visit(logicalview.Claim{Stage: logicalview.Stage{Origin: last.Stream, OriginLaunch: last.Creator}, Evidence: &logicalview.Evidence{Selected: record.SelectedRef{Certificate: cert}}})
		})
		next := record.Launch{Node: last.Creator.Node, Incarnation: record.UUID{3, 2}}
		if err != nil || !pos.grant(next, last.Stream) {
			t.Fatal(name, err)
		}
		if at := pos.moved[last.Stream].Since; at != cert {
			t.Errorf("%s: the search starts at %d, behind a seal that may lie between 2 and 9", name, at.Sequence)
		}
	}
}
