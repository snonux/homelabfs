package takeover

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/survey"
)

// The seal before a frame has no kind to show (finding 14 of docs/reviews/REVIEW-ad5-t15.md). It counts behind the end of a journal that the
// report names, whole or by its cut end, and not where a recovery writes: in the journal of the report, and in a later one.
func TestASealIsAWordBehindANamedJournal(t *testing.T) {
	b := launch(nodeB, lifeB)
	journal := func(n byte) record.OriginStream {
		s := streamOf(b)
		s.Journal = id(n)
		return s
	}
	work, cut, later := journal(71), journal(72), journal(73)
	set := survey.Set{Stream: streamOf(b), Refs: []record.NormalRef{{Creator: b}}, Records: []record.OriginCloseReport{{
		Frontiers: []record.NormalFrontier{{Stream: work, Durable: 6}, {Stream: streamOf(b), Durable: 2}},
		Cuts:      []record.TornTail{{Stream: cut, Sequence: 1}}}}}
	for _, x := range []struct {
		name   string
		stream record.OriginStream
		at     uint64
		want   bool
	}{{"the next one", work, 7, true}, {"one that is there", work, 6, false}, {"of a cut first frame", cut, 1, true},
		{"behind the report", streamOf(b), 3, false}, {"a journal without a name", later, 4, false}, {"of A", streamOf(launch(nodeA, lifeA)), 9, false}} {
		if err := more(set, record.ReportHoldings{Began: []record.BegunFrame{{Stream: x.stream, Sequence: x.at}}}); (err != nil) != x.want {
			t.Errorf("%s: %v", x.name, err)
		}
	}
}
