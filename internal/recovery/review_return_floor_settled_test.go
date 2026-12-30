package recovery

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Review of the cures of 9d5: in a scan above a floor only what lies below its first frame is
// settled unseen. The first frame itself, one above it, and one that is not there keep the
// launch open, and so does each fragment of a scan from the first frame of the stream on.
func TestReviewAboveAFloorOnlyWhatIsBelowIsSettled(t *testing.T) {
	stream := record.OriginStream{Origin: record.UUID{3}, Journal: record.UUID{4}}
	old, next := record.Launch{Node: stream.Origin, Incarnation: record.UUID{29}}, record.Launch{Node: stream.Origin, Incarnation: record.UUID{30}}
	fragment := func(n uint64) record.NormalRef {
		return record.NormalRef{Stream: stream, Sequence: n, Kind: record.NormalFragmentKind, Creator: old, SHA256: record.Hash{byte(n)}}
	}
	scan := func(first uint64, listed ...uint64) []Frame {
		r := record.LifetimeReport{Old: old, Successor: next}
		for _, n := range listed {
			r.Fragments = append(r.Fragments, fragment(n))
		}
		return []Frame{
			{Ref: fragment(first), Record: record.NormalRecord{Payload: record.OriginFragment{GrantBytes: []byte("no choice")}}},
			{Ref: record.NormalRef{Stream: stream, Sequence: first + 1, Kind: record.NormalLifetimeReportKind, Creator: next}, Record: record.NormalRecord{Payload: r}},
		}
	}
	for _, tc := range []struct {
		name   string
		first  uint64
		listed []uint64
		closed bool
	}{
		{"all below", 50, []uint64{41, 49}, true},
		{"the first frame", 50, []uint64{50}, false},
		{"below and the first", 50, []uint64{49, 50}, false},
		{"above and missing", 50, []uint64{49, 52}, false},
		{"no floor", 1, []uint64{1}, false},
	} {
		if got := closedLaunch(scan(tc.first, tc.listed...), old); got != tc.closed {
			t.Errorf("%s: closed %v", tc.name, got)
		}
	}
	if closedLaunch(scan(50, 41)[:1], old) {
		t.Error("closed without a report above the floor")
	}
}
