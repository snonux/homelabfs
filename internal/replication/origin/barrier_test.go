package origin

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

type barrierCall struct {
	to  record.Launch
	req BarrierRequest
}

func (p *recordingPeer) Barrier(_ context.Context, to record.Launch, req BarrierRequest) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.barriers = append(p.barriers, barrierCall{to: to, req: req})
	return nil
}

// body is A's barrier body for a cut at serial covering O's prefix through.
func (w *world) body(serial, through uint64) record.NormalBarrier {
	cut := record.SelectedRef{Slot: w.slot(serial), Certificate: record.NormalRef{Stream: w.aStream, Sequence: 9, Creator: w.authority.Sequencer, Kind: record.NormalSelectionKind}}
	last := record.NormalRef{Stream: w.origin, Sequence: through, Creator: w.launch, Kind: record.NormalResultKind}
	other := w.origin
	other.Origin, other.Journal = uid(0x88), uid(0x89)
	return record.NormalBarrier{Authority: w.authority, Origin: w.origin, Recipient: w.authority.Sequencer,
		Cuts: []record.NormalCut{{Volume: w.origin.Volume, Selected: cut}},
		Sources: []record.SourceCoverage{ // codec set order: 0x88 before 0xaa
			{Stream: other, Holder: record.Launch{Node: uid(0x88), Incarnation: uid(0x8a)}, Through: 4, Last: record.NormalRef{Stream: other, Sequence: 4, Creator: record.Launch{Node: uid(0x88), Incarnation: uid(0x8a)}, Kind: record.NormalResultKind}},
			{Stream: w.origin, Holder: w.launch, Through: through, Last: last},
		}}
}

// After a committed write, fsync syncs one barrier frame naming A's cut,
// sends it with DURABLE to M=A and completes only on A's DONE for that frame.
func TestBarrierSyncsCutAndWaitsForDone(t *testing.T) {
	w := newWorld(t)
	w.complete(0xad, 1)
	op := uid(0xb1)
	if st, err := w.o.SubmitBarrier(ctx, op, FileSync); err != nil || st.State != BarrierSubmitted {
		t.Fatalf("submit barrier %+v %v", st, err)
	}
	if len(w.peer.barriers) != 1 || w.peer.barriers[0].to != w.authority.Sequencer || w.peer.barriers[0].req != (BarrierRequest{Operation: op, Origin: w.origin, Scope: FileSync}) {
		t.Fatalf("barrier request %+v", w.peer.barriers)
	}
	sent := w.peer.count()
	b := w.body(1, 3)
	if err := w.o.HandleBarrier(ctx, op, b); err != nil {
		t.Fatal(err)
	}
	r, ref := w.source.last(t)
	if got, ok := r.Payload.(record.NormalBarrier); !ok || r.Operation != op || len(got.Sources) != 2 || ref.Sequence != 4 {
		t.Fatalf("barrier frame %+v at %d", r.Payload, ref.Sequence)
	}
	tail := w.peer.sent[sent:]
	if len(tail) != 2 || tail[0].frame == nil || tail[0].to != w.authority.Sequencer {
		t.Fatalf("barrier frame not sent to M: %+v", tail)
	}
	if d, ok := tail[1].control.Payload.(record.Durable); !ok || d.Last != ref || d.Through != ref.Sequence {
		t.Fatalf("durable %+v", tail[1].control.Payload)
	}
	// Redelivery of the same body writes nothing new; another body is refused.
	if err := w.o.HandleBarrier(ctx, op, b); err != nil || len(w.source.kinds(t)) != 4 {
		t.Fatalf("redelivered barrier %v", err)
	}
	if err := w.o.HandleBarrier(ctx, op, w.body(2, 3)); !errors.Is(err, ErrRefused) {
		t.Fatalf("second barrier body %v", err)
	}
	if st, _ := w.o.BarrierStatus(op); st.State != BarrierSynced || st.Barrier == nil || *st.Barrier != ref {
		t.Fatalf("status before DONE %+v", st)
	}
	other := ref
	other.SHA256[0] ^= 1
	if err := w.o.HandleBarrierDone(ctx, op, &other); !errors.Is(err, ErrRefused) {
		t.Fatalf("DONE for another frame %v", err)
	}
	if err := w.o.HandleBarrierDone(ctx, op, nil); !errors.Is(err, ErrRefused) {
		t.Fatalf("empty DONE after a synced barrier %v", err)
	}
	if err := w.o.HandleBarrierDone(ctx, op, &ref); err != nil {
		t.Fatal(err)
	}
	if st, err := w.o.WaitBarrier(ctx, op); err != nil || st.State != BarrierDone {
		t.Fatalf("wait %+v %v", st, err)
	}
}

// A barrier body that is not for this origin, its M, the installed
// authority, or claims coverage of O frames that do not exist is refused and
// writes nothing.
func TestBarrierBodyChecks(t *testing.T) {
	w := newWorld(t)
	w.complete(0xad, 1)
	op := uid(0xb1)
	if _, err := w.o.SubmitBarrier(ctx, op, DirectorySync); err != nil {
		t.Fatal(err)
	}
	frames := len(w.source.kinds(t))
	stranger := w.authority
	stranger.ManifestVersion++
	for name, edit := range map[string]func(*record.NormalBarrier){
		"other stream":      func(b *record.NormalBarrier) { b.Origin.Journal = uid(0xee) },
		"B stands in for M": func(b *record.NormalBarrier) { b.Recipient = w.authority.OwnerPartner },
		"other authority":   func(b *record.NormalBarrier) { b.Authority = stranger },
		"no cut":            func(b *record.NormalBarrier) { b.Cuts = nil },
		"cut of another sequencer": func(b *record.NormalBarrier) {
			stale := record.Launch{Node: w.authority.Sequencer.Node, Incarnation: uid(0x56)}
			b.Cuts[0].Selected.Slot.Sequencer, b.Cuts[0].Selected.Certificate.Creator = stale, stale
		},
		"unwritten own coverage": func(b *record.NormalBarrier) {
			b.Sources[1].Through, b.Sources[1].Last.Sequence = 9, 9
		},
		"own coverage held elsewhere": func(b *record.NormalBarrier) {
			b.Sources[1].Holder = w.authority.OwnerPartner
		},
	} {
		b := w.body(1, 3)
		edit(&b)
		if err := w.o.HandleBarrier(ctx, op, b); !errors.Is(err, ErrRefused) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if err := w.o.HandleBarrier(ctx, uid(0xb2), w.body(1, 3)); !errors.Is(err, ErrRefused) {
		t.Fatalf("barrier for an unknown operation %v", err)
	}
	if n := len(w.source.kinds(t)); n != frames {
		t.Fatalf("refused barriers wrote %d frames", n-frames)
	}
}

// An empty DONE (nothing selected before the barrier) completes it without a
// frame. Barrier and request operation IDs never collide.
func TestBarrierEmptyDoneAndIdentity(t *testing.T) {
	w := newWorld(t)
	if _, err := w.o.SubmitBarrier(ctx, uid(0xb1), VolumeSync); err != nil {
		t.Fatal(err)
	}
	if err := w.o.HandleBarrierDone(ctx, uid(0xb1), nil); err != nil {
		t.Fatal(err)
	}
	if st, err := w.o.WaitBarrier(ctx, uid(0xb1)); err != nil || st.State != BarrierDone || st.Barrier != nil || len(w.source.kinds(t)) != 0 {
		t.Fatalf("empty barrier %+v %v", st, err)
	}
	if _, err := w.o.Submit(ctx, w.request(0xb1)); !errors.Is(err, ErrIDConflict) {
		t.Fatalf("request reusing a barrier ID %v", err)
	}
	if _, err := w.o.Submit(ctx, w.request(0xad)); err != nil {
		t.Fatal(err)
	}
	if _, err := w.o.SubmitBarrier(ctx, uid(0xad), FileSync); !errors.Is(err, ErrIDConflict) {
		t.Fatalf("barrier reusing a request ID %v", err)
	}
}

// A barrier sync error is uncertain: the barrier never completes and the
// origin is gated.
func TestBarrierSyncErrorIsUncertain(t *testing.T) {
	w := newWorld(t)
	w.complete(0xad, 1)
	op := uid(0xb1)
	if _, err := w.o.SubmitBarrier(ctx, op, DataSync); err != nil {
		t.Fatal(err)
	}
	w.source.fail = func(r record.NormalRecord) bool { _, ok := r.Payload.(record.NormalBarrier); return ok }
	if err := w.o.HandleBarrier(ctx, op, w.body(1, 3)); !errors.Is(err, ErrUncertain) {
		t.Fatalf("barrier sync error %v", err)
	}
	if st, err := w.o.WaitBarrier(ctx, op); !errors.Is(err, ErrUncertain) || st.State != BarrierUncertain {
		t.Fatalf("wait %+v %v", st, err)
	}
	if _, err := w.o.SubmitBarrier(ctx, uid(0xb2), FileSync); !errors.Is(err, ErrBlocked) {
		t.Fatalf("barrier while gated %v", err)
	}
}
