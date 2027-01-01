package transport

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// The release of a trim and the opening of a journal go as PROGRESS and as DATA, and as no answer and no acceptance.
func TestWhatOnlyFillsACopyGoesAsProgress(t *testing.T) {
	stream := record.OriginStream{Cluster: uid(1), Volume: uid(2), Generation: uid(3), Configuration: uid(4), Epoch: 1, Origin: uid(12), Journal: uid(5)}
	of := record.Launch{Node: uid(12), Incarnation: uid(13)}
	floors := make([]record.CategoryFloor, record.RetentionCategories)
	for i := range floors {
		floors[i] = record.CategoryFloor{Category: uint16(i + 1), State: record.FloorNone}
	}
	last := record.NormalRef{Stream: stream, Sequence: 1, Creator: of, Kind: record.NormalOpen, SHA256: record.Hash{6}}
	for sequence, p := range map[uint64]any{
		1: record.OriginOpen{Segment: stream.Journal, MaximumBytes: 1 << 20},
		2: record.SourceRelease{Authority: record.Hash{1}, Stream: stream, Through: 1, Last: last, Seal: record.Hash{2}, Checkpoint: record.Hash{3}, Lease: uid(31), Floors: floors},
	} {
		body, err := record.EncodeNormal(record.NormalRecord{Stream: stream, Sequence: sequence, Operation: uid(30), Creator: of, Payload: p})
		if err != nil {
			t.Fatal(err)
		}
		for kind, want := range map[Kind]bool{Progress: true, Data: true, StatusReply: false, Accepted: false} {
			if err := validateNormalBody(Frame{Kind: kind, Body: body}); (err == nil) != want {
				t.Errorf("%T as kind %d: %v", p, kind, err)
			}
		}
	}
}
