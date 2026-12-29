package segment

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// The last frame comes first, false ends the walk, and a trimmed stream ends at its base.
func TestOriginSourceEachBack(t *testing.T) {
	f := newAnchorFixture(t)
	a := f.released(t)
	walk := func(s *OriginSource, ctx context.Context, n int) (seen []uint64, first uint64, err error) {
		first, err = s.EachBack(ctx, func(b []byte, ref record.NormalRef) (bool, error) {
			if !bytes.Equal(b, f.frames[ref.Sequence]) {
				t.Errorf("frame %d has other bytes", ref.Sequence)
			}
			seen = append(seen, ref.Sequence)
			return len(seen) != n, nil
		})
		return seen, first, err
	}
	s := f.mustOpen(t)
	if seen, first, err := walk(s, f.ctx, 0); err != nil || first != 1 || !slices.Equal(seen, []uint64{9, 8, 7, 6, 5, 4, 3, 2, 1}) {
		t.Fatalf("%v from %d: %v", seen, first, err)
	}
	if seen, _, err := walk(s, f.ctx, 2); err != nil || !slices.Equal(seen, []uint64{9, 8}) {
		t.Fatalf("%v: %v", seen, err)
	}
	over, cancel := context.WithCancel(f.ctx)
	cancel()
	if seen, _, err := walk(s, over, 0); !errors.Is(err, context.Canceled) || len(seen) != 0 {
		t.Fatalf("%v: %v", seen, err)
	}
	bad := errors.New("bad")
	if _, err := s.EachBack(f.ctx, func([]byte, record.NormalRef) (bool, error) { return true, bad }); !errors.Is(err, bad) {
		t.Fatal(err)
	}
	f.writeAnchor(t, a)
	f.unlinkFrames(t, 1, 6)
	f.unlink(t, originSealName(0), originSealName(1))
	f.sim.Crash()
	if seen, first, err := walk(f.mustOpen(t), f.ctx, 0); err != nil || first != 7 || !slices.Equal(seen, []uint64{9, 8, 7}) {
		t.Fatalf("%v from %d: %v", seen, first, err)
	}
}
