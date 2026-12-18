package simtest

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/delivery"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/retention"
	"git.buetow.org/homelabfs/internal/sim"
)

// SN05: R05, an async replica disconnected through sustained writes and an
// owner change (Simulation.md, "R05: async replica disconnected through
// sustained writes and an owner change"). The harness is delivery.go; the
// steps below are the spec's step table. Every run checks the oracle on the
// whole trace; the gate checks are direct assertions on delivery.Derive,
// retention.Calculate and promotion.Choose.

// r05Variant selects the main run, the CC cell or the dropped-obligation
// negative.
type r05Variant struct {
	cc          bool // steps 3 in overlapping same-offset pairs from D and E
	dropOld     bool // negative: A' derives from its own stream only
	partitioned int  // step-3 slots (pairs count twice)
}

var r05Main = r05Variant{partitioned: 10}

// TestTraceR05AsyncReplicaThroughOwnerChange is the main R05 run in every
// rotation of A, B and C over the replica machines and every seed.
func TestTraceR05AsyncReplicaThroughOwnerChange(t *testing.T) {
	t.Parallel()
	eachRotation(t, func(t *testing.T, seed uint64, rot Rotation) {
		r05Run(t, NewDelivery(NewRotated(t, seed, rot), openR05Receiver), r05Main)
	})
}

// TestTraceR05ConcurrentCell is the CC cell: step 3 issues overlapping
// conflicting writes from D and E on the same range of "f" (ρ0, 8 seeds).
func TestTraceR05ConcurrentCell(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, w *World) {
		r05Run(t, NewDelivery(w, openR05Receiver), r05Variant{cc: true, partitioned: 10})
	})
}

// TestTraceR05DroppedObligationRefuted: the new owner derives obligations
// from its own stream only and nobody forwards old A's stream. The A' gate
// check and the final external-record comparison both flag it.
func TestTraceR05DroppedObligationRefuted(t *testing.T) {
	t.Parallel()
	each(t, func(t *testing.T, w *World) {
		r05Run(t, NewDelivery(w, openR05Receiver), r05Variant{dropOld: true, partitioned: 10})
	})
}

// r05Receiver adapts C's real receiver.Receiver, opened on C's origin disk
// beside its own stream, to the harness.
type r05Receiver struct{ r *receiver.Receiver }

func openR05Receiver(dw *DeliveryWorld) Replica {
	disk, err := dw.machines[NodeC].runtime.Disk("origin")
	if err != nil {
		dw.fatal("disk C: %v", err)
	}
	r, err := receiver.Open(dw.Ctx, receiver.Config{Backend: disk, Self: dw.Launch(NodeC), Authority: dw.Authority, Volume: dw.volume,
		Own: dw.O[NodeC].Source.OriginSource, OwnStream: dw.Stream(NodeC), Interval: time.Second,
		Now: func() time.Time { dw.clock = dw.clock.Add(time.Hour); return dw.clock }})
	if err != nil {
		dw.fatal("receiver C: %v", err)
	}
	return r05Receiver{r}
}

func (x r05Receiver) Ingest(ctx context.Context, forwarder record.UUID, frame []byte) (record.OriginStream, error) {
	rep, err := x.r.Ingest(ctx, forwarder, frame)
	return rep.Stream, err
}

// Progress is C's latest durable checkpoint for s, flushed first when due.
func (x r05Receiver) Progress(ctx context.Context, s record.OriginStream) (delivery.Progress, error) {
	if _, err := x.r.Need(ctx, s); err != nil {
		return delivery.Progress{}, err
	}
	if err := x.r.Flush(ctx); err != nil {
		return delivery.Progress{}, err
	}
	rep, err := x.r.Need(ctx, s)
	if err != nil {
		return delivery.Progress{}, err
	}
	if len(rep.Checkpoint) > 0 { // only a valid checkpoint may discharge
		r, err := record.DecodeNormal(rep.Checkpoint)
		if err != nil {
			return delivery.Progress{}, err
		}
		if _, err := receiver.ValidateCheckpoint(r); err != nil {
			return delivery.Progress{}, err
		}
	}
	return delivery.Progress{Checkpoint: rep.Checkpoint, Received: rep.Through, HoleAt: rep.HoleAt}, nil
}

func r05Run(t *testing.T, dw *DeliveryWorld, v r05Variant) {
	t.Helper()
	r05Step1(t, dw)
	dw.PartitionBulk(NodeC)
	before := r05Step3(t, dw, v)
	tw := r05Step4(t, dw, before, v)
	dw.HealBulk(NodeC)
	dw.Deliver()
	r05Step7(t, dw, tw, v)
}

// r05Step1 runs a slot from D and one from E and delivers until C has zero
// lag on every stream (A's, D's and E's).
func r05Step1(t *testing.T, dw *DeliveryWorld) {
	t.Helper()
	dw.Slot("w1", NodeD, 0)
	dw.Slot("w2", NodeE, 2)
	dw.Deliver()
	d := dw.Derive(dw.Evidence())
	if got := r05Converged(dw, d); len(got) != 0 {
		t.Fatalf("step 1 not converged: %q", got)
	}
}

// r05Step3 writes through the delivery-only partition: every completion
// returns without C, C's lag grows on every stream, retention keeps every
// frame owed to C, backpressure rises without reaching Pause, and the
// pressure variant pauses with a named cause and drops no frame. It returns
// the obligations to C before the owner change.
func r05Step3(t *testing.T, dw *DeliveryWorld, v r05Variant) []delivery.Obligation {
	t.Helper()
	behind := map[record.OriginStream]uint64{}
	for i := 0; i < v.partitioned; {
		offset := int64(4 + 2*i)
		var calls []*Call
		if v.cc {
			calls = dw.Pair(fmt.Sprintf("p%d", i), offset)
		} else {
			calls = []*Call{dw.Slot(fmt.Sprintf("s%d", i), []Node{NodeD, NodeE}[i%2], offset)}
		}
		i += len(calls)
		for _, c := range calls {
			if r := dw.History.Reply(c); r == nil || r.Status != "committed" {
				t.Fatalf("%s waited on C: reply %+v", c.Attempt, r)
			}
		}
		dw.Deliver()
		in := dw.Evidence()
		d := dw.Derive(in)
		r05LagGrows(t, dw, d, behind)
		r05Retains(t, dw, in, d)
	}
	d := dw.Derive(dw.Evidence())
	for _, s := range dw.Owed() {
		if l, ok := dw.LagOf(d, s); !ok || l.FramesBehind == 0 {
			t.Fatalf("stream of %x not behind at C after step 3: %+v", s.Origin[:4], l)
		}
	}
	if n := dw.OwedFrames(d); n < 32 {
		t.Fatalf("step 3 owes C only %d frames, want at least 32", n)
	}
	return d.Obligations
}

// r05LagGrows requires C's lag to be non-decreasing on every owed stream.
func r05LagGrows(t *testing.T, dw *DeliveryWorld, d delivery.Derivation, behind map[record.OriginStream]uint64) {
	t.Helper()
	for _, s := range dw.Owed() {
		l, ok := dw.LagOf(d, s)
		if !ok || l.FramesBehind < behind[s] {
			t.Fatalf("lag of %x shrank or vanished during the partition: %+v (was %d)", s.Origin[:4], l, behind[s])
		}
		behind[s] = l.FramesBehind
	}
}

// r05Retains is the retention gate check of step 3, with the pressure
// variant and the release-owed negative on the same evidence.
func r05Retains(t *testing.T, dw *DeliveryWorld, in delivery.Input, d delivery.Derivation) {
	t.Helper()
	rep := dw.Retention(in, R05QueueLimit)
	if got := RetainsOwed(rep, d, dw.Launch(NodeC)); len(got) != 0 {
		t.Fatalf("retention released frames owed to C: %q", got)
	}
	if rep.Backpressure.Level == retention.LevelPause {
		t.Fatalf("sized queue paused admission: %v", rep.Backpressure.Reasons)
	}
	if !slices.ContainsFunc(rep.Backlog, func(b retention.ReplicaBacklog) bool { return b.Replica == dw.Launch(NodeC) && b.BytesBehind > 0 }) {
		t.Fatalf("no backlog for C: %+v", rep.Backlog)
	}
	small := dw.Retention(in, 1)
	if small.Backpressure.Level != retention.LevelPause || len(small.Backpressure.Reasons) == 0 {
		t.Fatalf("pressure variant did not pause with a cause: %+v", small.Backpressure)
	}
	if got := RetainsOwed(small, d, dw.Launch(NodeC)); len(got) != 0 || !slices.Equal(r05Keeps(small), r05Keeps(rep)) {
		t.Fatalf("pressure dropped a frame owed to C: %q", got)
	}
	bad := in
	bad.Replicas = nil // release-owed: C's obligations are not consulted
	if got := RetainsOwed(retention.Calculate(dw.RetentionInput(bad, R05QueueLimit)), d, dw.Launch(NodeC)); len(got) == 0 {
		t.Fatal("release-owed negative not flagged")
	}
}

func r05Keeps(r retention.Report) []uint64 {
	var out []uint64
	for _, s := range r.Streams {
		out = append(out, s.Keep)
	}
	return out
}

// r05Step4 is the owner change on the crash path: A crashes and restarts
// recovery-only from its intact disk; promotion.Choose picks A' = B and
// B' = A's new launch (C lacks the graph); C answers the close over its
// control link and the controller serves. Gate check: the obligations to C
// that A' derives from durable evidence cover every stream with owed tails
// at least as far as before.
func r05Step4(t *testing.T, dw *DeliveryWorld, before []delivery.Obligation, v r05Variant) *TransitionWorld {
	t.Helper()
	dw.History.Read("before-crash")
	dw.CrashA()
	dw.RestartA()
	if p := dw.ChoosePair(); !p.Ready() || p.A != dw.Launch(NodeB) || p.B != dw.Launch(NodeA) {
		t.Fatalf("pair %+v, want A' = B and B' = A's new launch", p)
	}
	tw := dw.Transition()
	tw.Begin()
	s, err := tw.Drive(4)
	served(t, tw, s, err, 0)
	after := dw.Derive(dw.Evidence())
	if got := ObligationsCover(before, after.Obligations); len(got) != 0 {
		t.Fatalf("A' lost obligations to C: %q", got)
	}
	own := dw.Derive(dw.Evidence(NodeA)) // dropped-obligation: own stream only
	if got := ObligationsCover(before, own.Obligations); len(got) == 0 {
		t.Fatal("dropped-obligation gate negative not flagged")
	}
	if !v.dropOld {
		dw.Forward()
	}
	return tw
}

// r05Step7 runs to quiescence and checks convergence against the external
// record (or, for the negative, that the comparison flags the loss).
func r05Step7(t *testing.T, dw *DeliveryWorld, tw *TransitionWorld, v r05Variant) {
	t.Helper()
	if len(dw.Record.Problems) != 0 {
		t.Fatalf("external record: %q", dw.Record.Problems)
	}
	d := dw.Derive(dw.Evidence())
	lost := dw.RecordCheck(dw.Record.Frames)
	if v.dropOld {
		if len(r05Converged(dw, d)) == 0 || len(lost) == 0 {
			t.Fatalf("dropped obligation not refuted: lag %q record %q", r05Converged(dw, d), lost)
		}
		return
	}
	if got := r05Converged(dw, d); len(got) != 0 {
		t.Fatalf("C not converged: %q", got)
	}
	if len(lost) != 0 {
		t.Fatalf("C's copies differ from the external record: %q", lost)
	}
	ram := dw.Record.Clone() // install-from-ram: D's last frame was never durable
	s := dw.Stream(NodeD)
	ram[s] = ram[s][:len(ram[s])-1]
	if got := dw.RecordCheck(ram); len(got) == 0 {
		t.Fatal("install-from-ram negative not flagged")
	}
	tw.SuccessorRead("final")
	if r := dw.History.Check(); r.Verdict != sim.ConcurrentPass {
		t.Fatalf("oracle %s: %s", r.Verdict, r.Reason)
	}
}

// r05Converged lists every owed stream on which C is not CURRENT.
func r05Converged(dw *DeliveryWorld, d delivery.Derivation) []string {
	var out []string
	for _, s := range dw.Owed() {
		if l, ok := dw.LagOf(d, s); !ok || l.State != delivery.StateCurrent || l.Through != l.OwedTail {
			out = append(out, fmt.Sprintf("stream of %x: %+v", s.Origin[:4], l))
		}
	}
	for _, ob := range d.Obligations {
		if ob.Replica == dw.Launch(NodeC) {
			out = append(out, fmt.Sprintf("owed %d..%d of %x", ob.From, ob.Through, ob.Stream.Origin[:4]))
		}
	}
	return out
}
