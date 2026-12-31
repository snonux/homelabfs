package takeover

// The second look of the independent reviews of the long look and of the room (task ad5; docs/reviews/REVIEW-ad5-long-look.md and
// REVIEW-ad5-seal-and-room.md). A test with Shows in its name held a gap, and its cure turned it round.

import (
	"encoding/binary"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Finding 8 of the long look, at the controller, turned round: V1 asks C once more behind the answer of B, so that no attempt ends as finished while nobody can write. If C is busy
// for a whole try then, the next try asks B again, and C under the name from before. So the word of C has to be of the ask that hears it, which the node sees to
// (TestReviewSecondLookShowsServesFromMemory), and that ask is behind the last answer of B.
func TestReviewSecondLookShowsV1TakesAnOldWord(t *testing.T) {
	d := serving(t)
	x := d.atC()
	a := x.start(d.command())
	names := uint64(0)
	x.cfg.NewID = func() (id record.UUID, err error) {
		names++
		binary.BigEndian.PutUint64(id[8:], names|1<<63)
		id[6] = 0x40
		return id, nil
	}
	first, now, atB, told, last := map[record.Hash]int{}, 0, 0, 0, record.Hash{}
	d.after = func(q ReportCall, part *record.ReportPart) error {
		if q.Ask.What != record.ReportServe {
			return nil
		}
		now++
		if q.Ask.To.Node == id(nodeB) {
			atB = now
			return nil
		}
		if last = q.Ask.Digest; first[last] == 0 {
			first[last] = now
		}
		if atB > 0 && now-first[last] < busyFor && len(first) == 2 { // the ask behind B's answer, for one try
			*part = record.ReportPart{Ask: q.Ask.Ask, By: part.By, State: record.ReportBusy}
			return nil
		}
		told = now
		return nil
	}
	if got := x.run(a); !a.over.Finished {
		t.Fatal(got)
	}
	if first[last] > atB || told <= atB {
		t.Fatalf("C was asked by a name of ask %d and told it at ask %d, B at ask %d, the end at ask %d", first[last], told, atB, now)
	}
}

// Finding 7 of the room, turned round: a line about the other node is read at the node of the controller, and does not say "this node".
func TestReviewSecondLookShowsTheWrongNodeInTheAdvice(t *testing.T) {
	b, c := Facts{By: launch(nodeB, lifeB), Space: roomOf(0)}, Facts{By: launch(nodeC, lifeC), Space: roomOf(200 << 20)}
	var l lines
	l.rooms(c, b) // the controller is at C, and B lacks the room
	if len(l) != 1 || !strings.HasPrefix(l[0].Reason, "node "+id(nodeB).String()) {
		t.Fatalf("%+v", l)
	}
	if !strings.Contains(l[0].Needs, "make room at the node that the reason names,") || strings.Contains(l[0].Needs, "this node") {
		t.Fatal(l[0].Needs)
	}
}
