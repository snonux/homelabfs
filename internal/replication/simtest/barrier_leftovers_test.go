package simtest

import (
	"context"
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/origin"
)

// R08 review leftovers, exercised through origin's public API.

// barrierSource is a contiguous in-RAM Source whose appends can fail.
type barrierSource struct {
	frames int
	fail   bool
}

func (s *barrierSource) Append(_ context.Context, frame []byte) (record.NormalRef, error) {
	if s.fail {
		return record.NormalRef{}, errors.New("injected barrier sync failure")
	}
	s.frames++
	return record.NormalReference(frame)
}

// barrierPeer accepts every send; it implements origin.BarrierPeer.
type barrierPeer struct{}

func (barrierPeer) Data(context.Context, record.Launch, []byte) error                  { return nil }
func (barrierPeer) Control(context.Context, record.Launch, record.NormalControl) error { return nil }
func (barrierPeer) Barrier(context.Context, record.Launch, origin.BarrierRequest) error {
	return nil
}

func barrierOrigin(t *testing.T) (*World, *origin.Origin, *barrierSource) {
	w := New(t, 1)
	src := &barrierSource{}
	o, err := origin.New(origin.Config{Authority: w.Authority, Stream: w.Stream(NodeC), Launch: w.Launch(NodeC), Session: w.Session(NodeC, NodeA), Next: 1,
		Source: src, Peer: barrierPeer{}, Now: func() record.Time { return record.Time{Seconds: 1} }})
	if err != nil {
		t.Fatal(err)
	}
	return w, o, src
}

// body is A's captured barrier body at serial 1 naming another origin's
// coverage (O has written nothing yet).
func barrierBody(w *World) record.NormalBarrier {
	a := w.Launch(NodeA)
	cut := record.SelectedRef{Slot: record.OrderedSlot{Authority: w.hash, Sequencer: a, Serial: 1}, Certificate: record.NormalRef{Stream: w.Stream(NodeA), Sequence: 1, Creator: a, Kind: record.NormalSelectionKind}}
	d := w.Launch(NodeD)
	last := record.NormalRef{Stream: w.Stream(NodeD), Sequence: 3, Creator: d, Kind: record.NormalResultKind}
	return record.NormalBarrier{Authority: w.Authority, Origin: w.Stream(NodeC), Recipient: a, Cuts: []record.NormalCut{{Volume: w.volume, Selected: cut}},
		Sources: []record.SourceCoverage{{Stream: w.Stream(NodeD), Holder: d, Through: 3, Last: last}}}
}

// m10: a second refusal with a different code is refused and changes
// nothing; the identical refusal is an idempotent no-op.
func TestBarrierSecondRefusalWithDifferentCode(t *testing.T) {
	t.Parallel()
	w, o, _ := barrierOrigin(t)
	id := w.uuid("barrier/m10")
	if _, err := o.SubmitBarrier(w.Ctx, id, origin.FileSync); err != nil {
		t.Fatal(err)
	}
	if err := o.HandleBarrierDone(w.Ctx, id, nil, fsapi.Busy); err != nil {
		t.Fatal(err)
	}
	if err := o.HandleBarrierDone(w.Ctx, id, nil, fsapi.Permission); !errors.Is(err, origin.ErrRefused) {
		t.Fatalf("second refusal with another code: %v", err)
	}
	if err := o.HandleBarrierDone(w.Ctx, id, nil, fsapi.Busy); err != nil {
		t.Fatalf("identical refusal: %v", err)
	}
	st, err := waitBounded(w, o, id)
	if st.State != origin.BarrierRefused || st.Code != fsapi.Busy || !errors.Is(err, origin.ErrBarrierRefused) || !errors.Is(err, fsapi.Busy) {
		t.Fatalf("status %+v err %v", st, err)
	}
}

// m12: after Revoke and an uncertain barrier sync, WaitBarrier returns the
// first gating error, in either order. The later event never replaces it.
func TestBarrierFirstGateWinsRevokeAndUncertainSync(t *testing.T) {
	t.Parallel()
	t.Run("uncertain sync then revoke", func(t *testing.T) {
		w, o, src := barrierOrigin(t)
		synced, waiting := w.uuid("barrier/synced"), w.uuid("barrier/waiting")
		submit(t, o, synced, waiting)
		src.fail = true
		if err := o.HandleBarrier(w.Ctx, synced, barrierBody(w)); !errors.Is(err, origin.ErrUncertain) {
			t.Fatalf("failing sync: %v", err)
		}
		o.Revoke(errors.New("revoked later"))
		if _, err := waitBounded(w, o, synced); !errors.Is(err, origin.ErrUncertain) {
			t.Fatalf("uncertain barrier: %v", err)
		}
		st, err := waitBounded(w, o, waiting)
		if st.State != origin.BarrierBlocked || !errors.Is(err, origin.ErrBlocked) || !errors.Is(err, origin.ErrUncertain) || strings.Contains(err.Error(), "revoked later") {
			t.Fatalf("waiting barrier %+v: %v", st, err)
		}
	})
	t.Run("revoke then uncertain sync", func(t *testing.T) {
		w, o, src := barrierOrigin(t)
		first, second := w.uuid("barrier/first"), w.uuid("barrier/second")
		submit(t, o, first, second)
		o.Revoke(errors.New("revoked first"))
		src.fail = true
		if err := o.HandleBarrier(w.Ctx, first, barrierBody(w)); !errors.Is(err, origin.ErrBlocked) || errors.Is(err, origin.ErrUncertain) {
			t.Fatalf("barrier body after revoke: %v", err)
		}
		for _, id := range []record.UUID{first, second} {
			st, err := waitBounded(w, o, id)
			if st.State != origin.BarrierBlocked || !errors.Is(err, origin.ErrBlocked) || errors.Is(err, origin.ErrUncertain) || !strings.Contains(err.Error(), "revoked first") {
				t.Fatalf("barrier %+v: %v", st, err)
			}
		}
		if src.frames != 0 {
			t.Fatal("a revoked origin synced a barrier frame")
		}
	})
}

func submit(t *testing.T, o *origin.Origin, ids ...record.UUID) {
	t.Helper()
	for _, id := range ids {
		if _, err := o.SubmitBarrier(context.Background(), id, origin.DataSync); err != nil {
			t.Fatal(err)
		}
	}
}
