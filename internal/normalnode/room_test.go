package normalnode

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// roomySource refuses everything unwritten.
type roomySource struct{ expected int }

func (*roomySource) Append(context.Context, []byte) (record.NormalRef, error) {
	return record.NormalRef{}, segment.ErrNoRoom
}
func (*roomySource) Admits([]byte) error        { return segment.ErrNoRoom }
func (s *roomySource) ExpectGrants(n int) error { s.expected = n; return segment.ErrNoRoom }

// The question for room reaches the segment source through every wrapper that
// normalnode puts between it and a role.
func TestRoomIsForwarded(t *testing.T) {
	src := &roomySource{}
	fenced := &fencedSource{source: src}
	if err := fenced.ExpectGrants(3); !errors.Is(err, segment.ErrNoRoom) || src.expected != 3 {
		t.Fatalf("expect: %v", err)
	}
	_, stream := serialStream(t)
	alloc, err := sequencer.NewStreamAllocator(stream, 1, fenced)
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewSerialStream(alloc)
	if err != nil {
		t.Fatal(err)
	}
	for name, a := range map[string]any{"fenced": fenced, "shared": s, "ledger": s.Ledger()} {
		if err := a.(sequencer.Admitter).Admits(nil); !errors.Is(err, segment.ErrNoRoom) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	var _ origin.GrantRoom = fenced
}
