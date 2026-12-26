package simtest

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/authz"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/transport"
)

// fsync submits a FileSync BARRIER at origin n and runs until A has issued
// it, so a request submitted afterwards queues behind the barrier.
func (w *World) fsync(n Node, name string) record.UUID {
	w.T.Helper()
	id := w.uuid("barrier/" + name)
	if _, err := w.O[n].Origin.SubmitBarrier(w.Ctx, id, origin.FileSync); err != nil {
		w.fatal("submit barrier: %v", err)
	}
	w.RunUntil(func() bool { return w.A.issued(id) })
	return id
}

// waitBarrier waits for a barrier with a short deadline. The world is
// synchronous, so after Run a barrier is finished or never will be; a
// regression then fails with the barrier's status instead of hanging.
func (w *World) waitBarrier(n Node, id record.UUID) (origin.BarrierStatus, error) {
	return waitBounded(w, w.O[n].Origin, id)
}

func waitBounded(w *World, o *origin.Origin, id record.UUID) (origin.BarrierStatus, error) {
	ctx, cancel := context.WithTimeout(w.Ctx, time.Second)
	defer cancel()
	st, err := o.WaitBarrier(ctx, id)
	if errors.Is(err, context.DeadlineExceeded) {
		st, _ = o.BarrierStatus(id)
		err = fmt.Errorf("barrier still unfinished (state %d): %w", st.State, err)
	}
	return st, err
}

func (s *Sequencer) issued(id record.UUID) bool {
	for _, e := range s.Events {
		if e.Kind == sequencer.BarrierIssued && e.Operation == id {
			return true
		}
	}
	return false
}

// grantedAt is the index of op's Granted event in A's event log, or -1.
func (s *Sequencer) grantedAt(op record.UUID) int {
	for i, e := range s.Events {
		if e.Kind == sequencer.Granted && e.Operation == op {
			return i
		}
	}
	return -1
}

// R08 composed: after an outside-R write by D commits, D's fsync captures a
// cut covering it, D syncs the NormalBarrier frame, M=A retains it, and A
// hands DONE to the network before it grants E's write queued behind the
// barrier. The barrier cut excludes E's write; a read after fsync sees D's.
func TestTraceBarrierAfterOutsideWrite(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, w *World) {
		w.Submit(NodeD, "d", write("f", 0, "DD"))
		w.Run()
		id := w.fsync(NodeD, "fsync")
		e := w.Submit(NodeE, "e", write("f", 2, "EE"))
		w.Run()
		if len(w.A.Dones) != 1 {
			t.Fatalf("dones %+v (E granted at event %d)", w.A.Dones, w.A.grantedAt(e.ID))
		}
		done := w.A.Dones[0]
		at := w.A.grantedAt(e.ID)
		if at < done.AtEvent {
			t.Fatalf("E granted at event %d, before DONE at event %d", at, done.AtEvent)
		}
		st, err := w.waitBarrier(NodeD, id)
		if err != nil || st.State != origin.BarrierDone || st.Barrier == nil {
			t.Fatalf("fsync: %+v %v", st, err)
		}
		if done.Done.Barrier != *st.Barrier || done.Done.Code != 0 || done.Done.Empty {
			t.Fatalf("DONE %+v, fsync frame %v", done.Done, *st.Barrier)
		}
		later := w.A.Events[at].Slot.Serial
		for _, c := range done.Done.Cuts {
			if c.Selected.Slot.Serial >= later {
				t.Fatalf("barrier cut %d includes the later write %d", c.Selected.Slot.Serial, later)
			}
		}
		requireBarrierFrame(t, w, NodeD, *st.Barrier)
		clean(t, w)
		if got := content(w.History.Read("after"), w.File()); got != "DDEE" {
			t.Fatalf("after %q", got)
		}
		linearizable(t, w)
		caught(t, w, "fsynced write missing", func(tr *sim.ConcurrentTrace) { setContent(tr, 0, w.File(), "abEE") })
	})
}

// requireBarrierFrame checks the barrier frame is durable in n's stream and
// held by M=A, and admitted as live DATA only with explicit opt-in.
func requireBarrierFrame(t *testing.T, w *World, n Node, ref record.NormalRef) {
	t.Helper()
	frames := w.O[n].Frames()
	if len(frames) != int(ref.Sequence) {
		t.Fatalf("%s's stream holds %d durable frames, barrier is frame %d", n, len(frames), ref.Sequence)
	}
	if _, ok := frames[ref.Sequence-1].(record.NormalBarrier); !ok {
		t.Fatalf("barrier frame not last durable in %s's stream: %T", n, frames[ref.Sequence-1])
	}
	raw, ok := w.A.Memory.Barrier(ref)
	if !ok {
		t.Fatal("M=A does not retain the barrier frame")
	}
	src, dst := w.Launch(n), w.Launch(NodeA)
	f := transport.Frame{Kind: transport.Data, Class: transport.Live, Session: w.Session(n, NodeA), Source: src.Node, SourceIncarnation: src.Incarnation,
		Destination: dst.Node, DestinationIncarnation: dst.Incarnation, Body: raw}
	if err := w.machines[NodeA].auth.Check(w.machines[n].identity(), f, transport.Incoming); err != nil {
		t.Fatal(err)
	}
	requireDefaultBarrierRefusal(t, w, n, f)
}

func requireDefaultBarrierRefusal(t *testing.T, w *World, n Node, f transport.Frame) {
	t.Helper()
	dst, src := w.Launch(NodeA), w.Launch(n)
	a, err := authz.New(dst)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Install(w.Authority); err != nil {
		t.Fatal(err)
	}
	if err := a.ExpectIncarnation(src); err != nil {
		t.Fatal(err)
	}
	descriptor, err := w.machines[n].auth.Advertise()
	if err != nil {
		t.Fatal(err)
	}
	peer := w.machines[n].identity()
	if err := a.Negotiate(peer, f.Session, descriptor); err != nil {
		t.Fatal(err)
	}
	if err := a.Declare(f.Session, a.Permitted(dst), a.Permitted(src)); err != nil {
		t.Fatal(err)
	}
	if err := a.MarkReady(f.Session); err != nil {
		t.Fatal(err)
	}
	if err := a.Check(peer, f, transport.Incoming); err == nil {
		t.Fatal("default authorizer admitted a barrier frame")
	}
	a.AdmitClientBarriers()
	if err := a.Check(peer, f, transport.Incoming); err != nil {
		t.Fatal(err)
	}
}

// A gated barrier surfaces its error to fsync and never reports success.
// Uncertain: D's barrier sync fails; WaitBarrier returns ErrUncertain, A
// never gets the proof, and its barrier keeps holding the closure, so E's
// write is not granted (recovery, R19, resolves it). Revoked: D loses
// eligibility after syncing the frame but before DONE arrives; WaitBarrier
// returns the gate error, the late DONE is refused, and A, having handed
// DONE to the network, grants E.
func TestTraceBarrierGatedErrorSurfaces(t *testing.T) {
	t.Parallel()
	t.Run("uncertain", func(t *testing.T) {
		each(t, func(t *testing.T, w *World) {
			w.Submit(NodeD, "d", write("f", 0, "DD"))
			w.Run()
			w.O[NodeD].Source.Fail = true
			id := w.fsync(NodeD, "fsync")
			e := w.Submit(NodeE, "e", write("f", 2, "EE"))
			w.Run()
			st, err := w.waitBarrier(NodeD, id)
			if !errors.Is(err, origin.ErrUncertain) || st.State != origin.BarrierUncertain || len(w.A.Dones) != 0 {
				t.Fatalf("uncertain fsync: %+v %v dones %d", st, err, len(w.A.Dones))
			}
			if len(w.Bus.Failed) != 1 || !errors.Is(w.Bus.Failed[0], origin.ErrUncertain) || w.A.grantedAt(e.ID) >= 0 {
				t.Fatalf("failed %v, E granted at %d", w.Bus.Failed, w.A.grantedAt(e.ID))
			}
			w.History.Read("after")
			linearizable(t, w)
		})
	})
	t.Run("revoked", func(t *testing.T) {
		each(t, func(t *testing.T, w *World) {
			w.Submit(NodeD, "d", write("f", 0, "DD"))
			w.Run()
			w.Bus.Fault(hold(to("done", NodeD)))
			id := w.fsync(NodeD, "fsync")
			e := w.Submit(NodeE, "e", write("f", 2, "EE"))
			w.Run()
			revoked := errors.New("session to A lost")
			w.O[NodeD].Origin.Revoke(revoked)
			w.Bus.ClearFaults()
			w.Bus.Release(all)
			w.Run()
			st, err := w.waitBarrier(NodeD, id)
			if !errors.Is(err, origin.ErrBlocked) || st.State != origin.BarrierBlocked {
				t.Fatalf("revoked fsync: %+v %v", st, err)
			}
			if len(w.Bus.Failed) != 1 || !errors.Is(w.Bus.Failed[0], origin.ErrBlocked) || w.A.grantedAt(e.ID) < w.A.Dones[0].AtEvent {
				t.Fatalf("failed %v, E granted at %d", w.Bus.Failed, w.A.grantedAt(e.ID))
			}
			if got := content(w.History.Read("after"), w.File()); got != "DDEE" {
				t.Fatalf("after %q", got)
			}
			linearizable(t, w)
		})
	})
}
