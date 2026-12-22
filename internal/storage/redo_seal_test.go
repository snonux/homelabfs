package storage

import (
	"bytes"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// TestRedoWriteBeforeSealRefused (S6b commit 5, M-g): on a floored kept
// record a redo write before BeginRedo sealed the L0 fails closed and
// changes no payload; after the seal the same write applies.
func TestRedoWriteBeforeSealRefused(t *testing.T) {
	f := reuseOSFixture(t)
	f.config.Trim, f.store.config.Trim = true, true
	x := commitObject
	f.apply(f.create("a", fsapi.Regular, x))
	for k := uint64(1); k <= 3; k++ {
		commitAt(t, f, 10*k, 10*k+5, k+1)
	}
	w := f.write(x, 50, bytes.Repeat([]byte("B"), 100))
	if err := f.store.Abandon(); err != nil {
		t.Fatal(err)
	}
	s, rec, err := Reopen(t.Context(), f.data, f.journal, f.config, f.position())
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer func() { _ = s.Close() }()
	if MarkSequence(rec.Floor) == 0 {
		t.Fatalf("kept record names no floor: %+v", rec.Floor)
	}
	err = s.ApplyAt(t.Context(), w, journalMark(f, 36, 4))
	if !errors.Is(err, errUnsealed) || !errors.Is(err, ErrIntegrity) {
		t.Fatalf("redo write before the seal: %v", err)
	}
	if e, _ := s.payloadLength(t.Context(), x); e.Length != 1 {
		t.Fatalf("refused write changed the payload: %+v", e)
	}
	plan := RedoPlan{Frames: 1, End: RedoEnd{Sequence: 36}, Objects: map[fsapi.ObjectID]*PlanObject{x: {Create: -1, Reclaim: -1}}}
	if err = s.BeginRedo(t.Context(), plan); err != nil {
		t.Fatalf("begin redo: %v", err)
	}
	if err = s.ApplyAt(t.Context(), w, journalMark(f, 36, 4)); err != nil {
		t.Fatalf("redo write after the seal: %v", err)
	}
}
