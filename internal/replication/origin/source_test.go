package origin

import (
	"context"
	"errors"
	"os"
	"path"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

var _ Source = (*segment.OriginSource)(nil)

// TestRealOriginSourceKeepsTheCompleteFragmentAcrossCrash drives the full
// trace over segment.OriginSource and rereads every durable frame after a
// simulated crash.
func TestRealOriginSourceKeepsTheCompleteFragmentAcrossCrash(t *testing.T) {
	sim, err := vfs.NewSimulator(vfs.Config{DataLoss: vfs.Lose})
	if err != nil {
		t.Fatal(err)
	}
	w := newWorld(t)
	dir := "."
	for _, part := range strings.Split(segment.OriginDirectory(w.origin), "/") {
		next := path.Join(dir, part)
		if err := sim.Mkdir(ctx, next, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			t.Fatal(err)
		}
		if err := sim.SyncDir(ctx, dir); err != nil {
			t.Fatal(err)
		}
		dir = next
	}
	src, err := segment.OpenOriginSource(ctx, sim, w.origin, segment.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	open, err := record.EncodeNormal(record.NormalRecord{Stream: w.origin, Sequence: 1, Operation: w.origin.Journal, Creator: w.launch, Payload: record.OriginOpen{Segment: w.origin.Journal, MaximumBytes: 1 << 20}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := src.Append(ctx, open); err != nil {
		t.Fatal(err)
	}
	tee := &teeSource{inner: src, mem: w.source}
	w.o = w.newOrigin(tee, 2)
	if st := w.complete(0xad, 1); st.State != Replied {
		t.Fatalf("status %+v", st)
	}
	sim.Crash()
	reopened, err := segment.OpenOriginSource(ctx, sim, w.origin, segment.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	for _, ref := range tee.refs {
		if _, err := reopened.Read(ctx, ref); err != nil {
			t.Fatalf("frame %d lost after crash: %v", ref.Sequence, err)
		}
	}
	if len(tee.refs) != 3 {
		t.Fatalf("durable frames %d", len(tee.refs))
	}
}

// teeSource appends to the real source and mirrors frames for inspection.
type teeSource struct {
	inner *segment.OriginSource
	mem   *memorySource
	refs  []record.NormalRef
}

func (s *teeSource) Append(c context.Context, frame []byte) (record.NormalRef, error) {
	ref, err := s.inner.Append(c, frame)
	if err != nil {
		return ref, err
	}
	s.refs = append(s.refs, ref)
	_, err = s.mem.Append(c, frame)
	return ref, err
}
