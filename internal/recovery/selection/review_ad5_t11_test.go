package selection

import (
	"os"
	"strconv"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// The survey of a pair has each frame twice, once from each disk (survey.Pair gives both the same journals). How long does one
// Select take by the number of slots? Each ask of L1 to M4 calls it twice: decides, and nextview.Build again.
func TestReviewT11SelectByTheNumberOfSlots(t *testing.T) {
	sizes := []int{250, 500} // 1,000 more take seconds; 8,192 took 102 s on 2026-12-30
	if n, _ := strconv.Atoi(os.Getenv("HOMELABFS_REVIEW_SLOTS")); n > 0 {
		sizes = []int{n}
	}
	for _, n := range sizes {
		s := newScenario(o1, o2)
		for i := range n {
			o := []record.Launch{o1, o2}[i%2]
			serial := s.grant(o)
			pos := uint64(i/2*3) + 2
			choice := s.choose(serial, o, pos, true)
			s.in.Selections = append(s.in.Selections, Selection{Ref: ref(nodeA, 2*uint64(n)+serial, record.NormalSelectionKind), Grant: grantRef(serial), Choice: choice, Commit: true})
			s.in.Results = append(s.in.Results, Result{Ref: ref(o, pos+1, record.NormalResultKind), Grant: grantRef(serial)})
		}
		s.closed(o1, 3, uint64(n))
		s.closed(o2, 3, uint64(n))
		s.source(holder(o1, uint64(3*n)), holder(o2, uint64(3*n)))
		in := &s.in
		in.Grants, in.Choices = append(in.Grants, in.Grants...), append(in.Choices, in.Choices...)
		in.Selections, in.Results = append(in.Selections, in.Selections...), append(in.Results, in.Results...)
		begin := time.Now()
		d := Select(*in)
		if len(d.Blocks) > 0 {
			t.Fatalf("%+v", d.Blocks[0])
		}
		t.Logf("%d slots: %v", n, time.Since(begin))
	}
}
