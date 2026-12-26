package origintxn

import (
	"crypto/sha256"
	"errors"
	"reflect"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

func reviewReplaySegment(t *testing.T, e *selection.End, segment record.UUID) (open, seal []byte) {
	t.Helper()
	p := record.OriginOpen{Segment: segment, MaximumBytes: 1024}
	if e.Through != 0 {
		prev := e.Frames[e.Through]
		p.Previous = &prev
	}
	add := func(payload any) []byte {
		t.Helper()
		e.Through++
		raw, err := record.EncodeNormal(record.NormalRecord{
			Stream: e.Stream, Sequence: e.Through, Operation: id(15), Payload: payload,
			Creator: record.Launch{Node: e.Stream.Origin, Incarnation: id(16)},
		})
		if err != nil {
			t.Fatal(err)
		}
		e.Frames[e.Through], err = record.NormalReference(raw)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	open = add(p)
	seal = add(record.OriginSeal{
		Segment: segment, First: e.Through, Last: e.Through,
		Bytes: uint64(len(open)), SHA256: sha256.Sum256(open),
	})
	return open, seal
}

// Two journals of the same origin use the same positions. Preserve the
// other stream even when its frames occur on either side of the join.
func TestReviewR15ReplayInterleaved(t *testing.T) {
	s := record.OriginStream{
		Cluster: id(1), Volume: id(2), Generation: id(3), Configuration: id(4),
		Epoch: 1, Origin: id(5), Journal: id(6),
	}
	end := selection.End{Stream: s, First: 1, Frames: make(map[uint64]record.NormalRef)}
	s.Journal = id(7)
	other := selection.End{Stream: s, First: 1, Frames: make(map[uint64]record.NormalRef)}
	a, b := reviewReplaySegment(t, &end, id(10))
	c, d := reviewReplaySegment(t, &end, id(11))
	x, y := reviewReplaySegment(t, &other, id(12))
	u, v := reviewReplaySegment(t, &other, id(13))
	prefix := [][]byte{a, b}
	got, err := joinArchive(end, prefix, [][]byte{x, c, y, d, u, v})
	if err != nil || !reflect.DeepEqual(got, [][]byte{x, a, b, c, y, d, u, v}) {
		t.Fatalf("interleaved join misplaced frames: %v", err)
	}
	// The other journal's fourth frame cannot supply this one's last.
	if _, err := joinArchive(end, prefix, [][]byte{x, c, y, u, v}); !errors.Is(err, ErrContradiction) {
		t.Fatalf("other journal completed a short suffix: %v", err)
	}
}
