package admin

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

// Tests of single guards of the snapshot server (t15 review, N1). Each fails
// when its guard is removed.

// blockingSnapshot holds every release until finish is closed.
type blockingSnapshot struct {
	*fakeSnapshot
	started chan struct{}
	finish  chan struct{}
}

func (b blockingSnapshot) BarrierRelease(ctx context.Context, set string, abort bool) (SnapshotBarrierStatus, error) {
	b.started <- struct{}{}
	<-b.finish
	return b.fakeSnapshot.BarrierRelease(ctx, set, abort)
}

// Controls are serialized: the two events of one are never split by another.
func TestSnapshotControlsBracketTheirEffect(t *testing.T) {
	c, f, a := snapConfig(t)
	b := blockingSnapshot{f, make(chan struct{}, 2), make(chan struct{})}
	c.Snapshot = b
	s := &Server{config: c}
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			s.snapshotControl(context.Background(), Peer{}, SnapshotRequest{Operation: OpSnapshotBarrierRelease, Set: snapSet, Abort: true}, true)
		})
	}
	<-b.started
	time.Sleep(200 * time.Millisecond) // time for the other control to go on
	if got := a.trail(); got != OpSnapshotBarrierRelease+":requested" {
		t.Errorf("audit during the first effect: %s", got)
	}
	close(b.finish)
	wg.Wait()
	pair := OpSnapshotBarrierRelease + ":requested " + OpSnapshotBarrierRelease + ":applied:REQUESTED"
	if got := a.trail(); got != pair+" "+pair {
		t.Fatalf("audit %s", got)
	}
}

// A server with only the loss hook reads the larger frames but serves no
// snapshot operation.
func TestSnapshotHookAbsentBesideLoss(t *testing.T) {
	c := testConfig(t)
	a := &auditTrail{}
	c.Audit = a.record
	c.Loss = func(context.Context, Peer, LossRequest) (LossReply, error) { return LossReply{}, nil }
	testServer(t, c)
	for _, op := range []string{OpSnapshotBarrierStatus, OpSnapshotBarrierRequest, OpSnapshotHoldAck, OpSnapshotBarrierRelease} {
		if r, err := call(t, c, Request{Operation: op}); err == nil || !strings.Contains(err.Error(), "control denied or unsupported") || r.Snapshot != nil {
			t.Fatalf("%s without the hook: %+v %v", op, r, err)
		}
	}
	if _, err := CallSnapshot(t.Context(), c.SocketPath, SnapshotRequest{Operation: OpSnapshotBarrierStatus, Set: snapSet}); err == nil || err.Error() != "invalid request" {
		t.Fatalf("document fields without the hook: %v", err)
	}
}

// The snapshot-only server reads frames up to 512 KiB, newline included, and
// not one byte more.
func TestSnapshotFrameBound(t *testing.T) {
	c, _, _ := snapConfig(t)
	testServer(t, c)
	frame := func(size int) string {
		s := `{"version":1,"operation":"snapshot-barrier-status","set":"` + snapSet + `"`
		return s + strings.Repeat(" ", size-len(s)-2) + "}" // and the newline
	}
	if r, err := rawCall(t, c.SocketPath, frame(maxSnapshotFrame)); err != nil || r.Snapshot == nil {
		t.Fatalf("a frame at the bound: %+v %v", r, err)
	}
	if _, err := rawCall(t, c.SocketPath, frame(maxSnapshotFrame+1)); err == nil || err.Error() != "invalid request frame" {
		t.Fatalf("a frame above the bound: %v", err)
	}
}
