package barrier

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/snapshot"
)

func checkpoint(t *testing.T) record.ClosureCheckpoint {
	h, err := record.NormalAuthorityHash(authority())
	if err != nil {
		t.Fatal(err)
	}
	k := captureResult().Cuts[0].Selected
	last := func(o byte, seq uint64) *record.NormalRef {
		return &record.NormalRef{Stream: stream(o), Sequence: seq, Creator: launch(o), Kind: record.NormalGrantKind, SHA256: hash(o)}
	}
	return record.ClosureCheckpoint{Checkpoint: id(0x01), Cluster: id(0xc1), Closure: id(0xc2), Authority: h, Cut: k,
		Volumes: []record.VolumeCut{{Volume: id(0xf1), Generation: id(0x22), Cut: k}},
		Sources: []record.SourceCut{{Stream: stream(nodeA), Anchor: 1, Through: 7, Last: last(nodeA, 7)},
			{Stream: stream(nodeC), Anchor: 3, Through: 9, Last: last(nodeC, 9)}},
		IssuedThrough: 2, Baseline: record.ArtifactRef{Name: "baseline", Length: 1, SHA256: hash(0xb1), ChunkSize: record.ClosureChunkSize, ChunkRoot: hash(0xb2)}}
}

func TestFromCheckpointDerivesCutsAndFloors(t *testing.T) {
	m := checkpoint(t)
	c, err := FromCheckpoint(m)
	if err != nil {
		t.Fatal(err)
	}
	d, err := record.ClosureCheckpointDigest(m)
	if err != nil {
		t.Fatal(err)
	}
	if c.Checkpoint != d || c.Authority != m.Authority {
		t.Fatal("checkpoint digest or authority not carried")
	}
	if len(c.Cuts) != 1 || c.Cuts[0].Volume != id(0xf1) || c.Cuts[0].Selected != m.Cut {
		t.Fatalf("cuts %+v", c.Cuts)
	}
	// One floor per source stream at its archive anchor, in wire order.
	want := []snapshot.Floor{{Stream: stream(nodeA), Floor: 1}, {Stream: stream(nodeC), Floor: 3}}
	if len(c.Floors) != 2 || c.Floors[0] != want[0] || c.Floors[1] != want[1] {
		t.Fatalf("floors %+v", c.Floors)
	}
	// The derived values encode as a CUT record.
	b := snapshot.Barrier{Closure: id(0xc2), Set: id(0x51), Phase: snapshot.PhaseCut, Previous: &record.NormalRef{Stream: stream(nodeA),
		Sequence: 1, Creator: launch(nodeA), Kind: snapshot.BarrierKind}, GateMS: 1, CutMS: 1, HoldMS: 1,
		Checkpoint: &c.Checkpoint, Cuts: c.Cuts, Floors: c.Floors}
	if _, err := snapshot.EncodeBarrier(b); err != nil {
		t.Fatal(err)
	}
}

func TestFromCheckpointRefusesAnEmptyCut(t *testing.T) {
	m := checkpoint(t)
	m.Sources = nil
	if _, err := FromCheckpoint(m); err == nil {
		t.Fatal("a checkpoint without sources produced floors")
	}
}

func TestClosureCapturerRunsClosureCapture(t *testing.T) {
	ctx := context.Background()
	viewErr := errors.New("view unavailable")
	c := ClosureCapturer{View: func(context.Context, record.UUID) (closure.View, closure.Meta, error) {
		return closure.View{}, closure.Meta{}, viewErr
	}}
	if _, err := c.Capture(ctx, id(0xc2)); !errors.Is(err, viewErr) {
		t.Fatalf("view error: %v", err)
	}
	// An empty view fails closure.Capture's own verification; the barrier
	// never records it.
	c.View = func(context.Context, record.UUID) (closure.View, closure.Meta, error) {
		return closure.View{Authority: authority()}, closure.Meta{Checkpoint: id(1)}, nil
	}
	if _, err := c.Capture(ctx, id(0xc2)); err == nil {
		t.Fatal("an empty view captured")
	}
	// A view of another closure is refused before capture.
	c.View = func(context.Context, record.UUID) (closure.View, closure.Meta, error) {
		a := authority()
		a.Closure = id(0xc9)
		return closure.View{Authority: a}, closure.Meta{}, nil
	}
	if _, err := c.Capture(ctx, id(0xc2)); err == nil {
		t.Fatal("a view of another closure captured")
	}
}
