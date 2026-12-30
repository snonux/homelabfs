package origintxn

import (
	"maps"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// A prefix is widened to what the checkpoints of the copies within it name, and what those name in turn. One
// behind the cut of its own stream counts for nothing, and a stream of another authority gets no cut.
func TestAPrefixHasWhatTheFrontiersWithinItName(t *testing.T) {
	stream := func(n byte) record.OriginStream { return record.OriginStream{Epoch: 1, Origin: record.UUID{n}} }
	ref := func(n byte, sequence uint64) record.NormalRef {
		return record.NormalRef{Stream: stream(n), Sequence: sequence, Kind: record.NormalFrontierKind, SHA256: record.Hash{n, byte(sequence)}}
	}
	frontier := func(at, of record.NormalRef) decoded {
		return decoded{ref: at, rec: record.NormalRecord{Payload: record.NormalFrontier{Stream: of.Stream, Durable: of.Sequence,
			Sources: []record.SourceCoverage{{Stream: of.Stream, Through: of.Sequence, Last: of}}}}}
	}
	last := ref(1, 5)
	cuts := map[record.OriginStream]record.SourceCut{stream(1): {Stream: stream(1), Anchor: 1, Through: 5, Last: &last}}
	widen(cuts, map[record.OriginStream][]decoded{
		stream(1): {frontier(ref(1, 4), ref(2, 3)), frontier(ref(1, 6), ref(2, 9)), frontier(ref(1, 3), ref(9, 1))},
		stream(2): {frontier(ref(2, 3), ref(3, 7)), frontier(ref(2, 4), ref(3, 8))},
		stream(3): {frontier(ref(3, 7), ref(1, 2))}, // below its cut already
	}, func(s record.OriginStream) (record.SourceCut, bool) {
		return record.SourceCut{Stream: s, Anchor: 1}, s != stream(9)
	})
	got := map[byte]uint64{}
	for s, c := range cuts {
		if c.Stream != s || c.Anchor != 1 || c.Last == nil || c.Last.Stream != s || c.Last.Sequence != c.Through {
			t.Fatalf("cut of %v: %+v", s.Origin, c)
		}
		got[s.Origin[0]] = c.Through
	}
	if want := map[byte]uint64{1: 5, 2: 3, 3: 7}; !maps.Equal(got, want) {
		t.Fatalf("widened to %v, want %v", got, want)
	}
}
