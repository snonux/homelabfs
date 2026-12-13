package placement

import (
	"context"
	"crypto/sha256"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

type fakeCopy struct {
	installed record.Hash
	through   map[record.OriginStream]uint64
	state     receiver.State
	flushed   int
	heads     map[record.OriginStream]record.NormalRef
}

func (c *fakeCopy) Head(_ context.Context, s record.OriginStream) (record.NormalRef, bool, error) {
	h, ok := c.heads[s]
	return h, ok, nil
}

func (c *fakeCopy) Flush(context.Context) error { c.flushed++; return nil }
func (c *fakeCopy) Status(s record.OriginStream) receiver.Status {
	return receiver.Status{State: c.state, Through: c.through[s]}
}
func (c *fakeCopy) InstalledCheckpoint(context.Context) (record.Hash, bool, error) {
	return c.installed, c.installed != (record.Hash{}), nil
}

// The staging view adds D to R(V) only; it is never the predecessor.
func TestStagingView(t *testing.T) {
	f := newFixture(t, []record.UUID{nA, nB, nC, nD}, vol1, vol2)
	pred := f.auths[f.initial]
	v, err := StagingView(pred, vol1, nD)
	if err != nil || !slices.Equal(replicasOf(v, vol1), sorted(nA, nB, nC, nD)) || !slices.Equal(replicasOf(v, vol2), sorted(nA, nB, nC)) {
		t.Fatalf("staging view: %v %+v", err, v.Volumes)
	}
	if !slices.Equal(replicasOf(pred, vol1), sorted(nA, nB, nC)) {
		t.Fatal("staging view changed the predecessor")
	}
	if h, _ := record.NormalAuthorityHash(v); h == f.initial {
		t.Fatal("staging view hashes like the predecessor")
	}
	if _, err := StagingView(pred, vol1, nC); err == nil {
		t.Fatal("staging view for a node already in R(V)")
	}
	if _, err := StagingView(pred, vol1, uid(0x99)); err == nil {
		t.Fatal("staging view for a node outside S")
	}
}

// Collect and Ready report "not yet" for an empty or lagging copy, another
// installed checkpoint, a blocked copy and a missing capacity reserve: an
// empty D is never a recovered replica.
func TestReadinessFromDurableCopy(t *testing.T) {
	ctx := t.Context()
	c0 := sha256.Sum256([]byte("c0"))
	s := record.OriginStream{Cluster: uid(1), Volume: vol1, Origin: nA, Journal: uid(0x61)}
	last := record.NormalRef{Stream: s, Sequence: 7, Kind: 1, SHA256: sha256.Sum256([]byte("f7"))}
	want := []record.SourceCut{{Stream: s, Anchor: 1, Through: 7, Last: &last}}
	d := record.Launch{Node: nD, Incarnation: uid(0x54)}
	cu := Catchup{Volume: vol1, Predecessor: sha256.Sum256([]byte("pred"))}
	req := ReadinessRequest{Attempt: uid(1), Volume: vol1, Predecessor: cu.Predecessor, Reserve: 100}
	empty := &fakeCopy{}
	if _, ok, err := Collect(ctx, empty, d, cu, c0, []record.OriginStream{s}); ok || err != nil {
		t.Fatalf("receipt from an empty D: %v %v", ok, err)
	}
	if _, ok, err := Ready(ctx, empty, req, c0, record.NormalCut{}, want, 1000); ok || err != nil {
		t.Fatalf("readiness from an empty D: %v %v", ok, err)
	}
	c := &fakeCopy{installed: c0, through: map[record.OriginStream]uint64{s: 5}, state: receiver.StateOK, heads: map[record.OriginStream]record.NormalRef{s: last}}
	rc, ok, err := Collect(ctx, c, d, cu, c0, []record.OriginStream{s})
	if !ok || err != nil || rc.Holder != d || rc.Checkpoint != c0 || rc.Sources[0].Through != 5 || c.flushed == 0 {
		t.Fatalf("receipt: %+v %v %v", rc, ok, err)
	}
	if _, ok, _ := Ready(ctx, c, req, c0, record.NormalCut{}, want, 1000); ok {
		t.Fatal("ready with the copy at 5 of 7")
	}
	if _, ok, err := Collect(ctx, c, d, cu, sha256.Sum256([]byte("other")), []record.OriginStream{s}); ok || err != nil {
		t.Fatalf("receipt over another installed checkpoint: %v %v", ok, err)
	}
	c.through[s] = 7
	if _, ok, _ := Ready(ctx, c, req, sha256.Sum256([]byte("other")), record.NormalCut{}, want, 1000); ok {
		t.Fatal("ready on another checkpoint")
	}
	if _, ok, _ := Ready(ctx, c, req, c0, record.NormalCut{}, want, 99); ok {
		t.Fatal("ready without the capacity reserve")
	}
	pr, ok, err := Ready(ctx, c, req, c0, record.NormalCut{}, want, 1000)
	if !ok || err != nil || pr.Checkpoint != c0 || pr.Transition != req.Attempt || pr.Reserve != 100 || pr.Replay == (record.Hash{}) {
		t.Fatalf("readiness: %+v %v %v", pr, ok, err)
	}
	c.state = receiver.StateOK + 1
	if _, ok, _ := Ready(ctx, c, req, c0, record.NormalCut{}, want, 1000); ok {
		t.Fatal("ready with a copy that is not OK")
	}
}

// B1: readiness compares D's durable head hash at each cut with the cut's
// Last. Two want lists that differ only in Last are never both ready, a cut
// without Last is refused, and so is a copy whose durable head is elsewhere.
func TestReadinessComparesHead(t *testing.T) {
	ctx := t.Context()
	c0 := sha256.Sum256([]byte("c0"))
	s := record.OriginStream{Cluster: uid(1), Volume: vol1, Origin: nA, Journal: uid(0x61)}
	ref := func(seq uint64, body string) *record.NormalRef {
		return &record.NormalRef{Stream: s, Sequence: seq, Kind: 1, SHA256: sha256.Sum256([]byte(body))}
	}
	req := ReadinessRequest{Attempt: uid(1), Volume: vol1, Predecessor: sha256.Sum256([]byte("pred")), Reserve: 100}
	c := &fakeCopy{installed: c0, through: map[record.OriginStream]uint64{s: 7}, state: receiver.StateOK, heads: map[record.OriginStream]record.NormalRef{s: *ref(7, "held")}}
	ready := func(last *record.NormalRef) (record.PlacementReadiness, bool) {
		pr, ok, err := Ready(ctx, c, req, c0, record.NormalCut{}, []record.SourceCut{{Stream: s, Anchor: 1, Through: 7, Last: last}}, 1000)
		if err != nil {
			t.Fatal(err)
		}
		return pr, ok
	}
	held, ok := ready(ref(7, "held"))
	if !ok {
		t.Fatal("not ready with the copy's own head")
	}
	if _, ok := ready(ref(7, "other bytes")); ok {
		t.Fatal("ready for a cut whose Last is not the copy's durable head")
	}
	if _, ok := ready(nil); ok {
		t.Fatal("ready for a cut without Last")
	}
	c.heads[s] = *ref(6, "held")
	if _, ok := ready(ref(7, "held")); ok {
		t.Fatal("ready with the durable head below the cut")
	}
	c.heads[s] = *ref(7, "other bytes")
	other, ok := ready(ref(7, "other bytes"))
	if !ok || other.Replay == held.Replay {
		t.Fatalf("Replay does not bind the stream hashes: %v %x", ok, other.Replay)
	}
	delete(c.heads, s)
	if _, ok := ready(ref(7, "held")); ok {
		t.Fatal("ready without a durable head")
	}
}
