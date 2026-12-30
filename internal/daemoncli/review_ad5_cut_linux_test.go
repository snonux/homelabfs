package daemoncli

import (
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// C alone lost its power in the middle of a write and started again beside an A and a B that live. Its new launch opens the copies behind the
// cut end, B goes on, and then everything goes down, with one more cut write at B. The cold start has the writes of before
// and of between (REVIEW-ad5-t15.md, "The cut end").
func TestReviewT15ACutEndThatLivedOn(t *testing.T) {
	l := newColdLab(t)
	l.goesDown(2)
	l.cutsNext(2, 130)
	l.rises(2, 41)
	l.p.await("C under the old authority again", func() bool { return l.serves[2].node.Replication().Installed() })
	l.p.must(1, createCommand(l.root, "beside the cut end"))
	for _, m := range []int{0, 1, 2} {
		l.goesDown(m)
	}
	l.p.ends()
	l.cutsNext(1, 0)
	l.powerWent(2)
	l.rises(1, 51)
	l.rises(2, 52)
	l.settled(1, 2)
	l.finishes(1)
	l.servesAgain()
	if _, err := l.p.call(2, clientRoot, fsapi.Command{Operation: fsapi.Lookup, Parent: l.root, Name: "beside the cut end", Unreferenced: true}); err != nil {
		t.Fatal(err) // B is the sequencer now, and answers no client
	}
}
