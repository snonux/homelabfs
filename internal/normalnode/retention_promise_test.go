package normalnode

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/retention"
)

// acceptPromise closes the fixture's authority at n. The tests call it from
// inside a pass, so it would never return if it waited for that pass.
func acceptPromise(n *Node) error {
	a := testAuthorityValue()
	r, err := n.Promises().Promise(context.Background(), a, ptPromise(id(90), a, 2), nil)
	if err == nil && r.Outcome != promise.Accepted {
		err = fmt.Errorf("promise %v", r.Outcome)
	}
	return err
}

// journalFiles are the frames and seals of the fixture's stream.
func (f *gcFixture) journalFiles() map[string]bool {
	out, dir := map[string]bool{}, segment.OriginDirectory(deliveryStream(id(2)))
	for n := range 12 {
		for _, name := range []string{fmt.Sprintf("%s/s%020d.hfsn", dir, n), fmt.Sprintf("%s/x%020d.seal", dir, n)} {
			if exists(f.disk, name) {
				out[name] = true
			}
		}
	}
	return out
}

// Review of fb5, N2: a promise accepted at any step of a trim is durable at
// once, without waiting for the pass or its disk, and stops the pass there:
// nothing more is unlinked, at most the publication that had begun completes,
// and no later pass starts. The journal opens and the next lifetime, whose
// authority nothing closes, finishes the trim.
func TestRetentionPromiseAtAnyStep(t *testing.T) {
	eachStep(t, func(t *testing.T, k int64, crash bool) bool {
		f := newGCFixture(t, 9, 7)
		var seen, renames atomic.Int64
		var node atomic.Pointer[Node]
		var before atomic.Pointer[map[string]bool]
		started, at := make(chan struct{}), ""
		step := func(op string) error {
			switch n := seen.Add(1); {
			case n == k+1:
				<-started
				if err := acceptPromise(node.Load()); err != nil {
					t.Error(err)
				}
				if (*f.trimCtx.Load()).Err() == nil {
					t.Errorf("the promise accepted at %q did not stop the pass", op)
				}
				files := f.journalFiles()
				before.Store(&files)
				at = op
			case n > k+1 && strings.HasPrefix(op, "rename "):
				renames.Add(1)
			}
			return nil
		}
		f.disk.step.Store(&step)
		n := f.start(t)
		node.Store(n)
		close(started)
		waitGC(t, n, func(o RetentionObservation) bool {
			return errors.Is(o.Err, errAuthorityFloor) || o.Err == nil && f.trimmed()
		})
		reached := seen.Load() > k
		if reached {
			morePasses(t, n, 1)
			taken := f.leasesTaken()
			if o := morePasses(t, n, 3); !errors.Is(o.Err, promise.ErrClosed) || o.Stopped != nil || f.leasesTaken() != taken {
				t.Errorf("passes under a closed authority: %+v, %d leases after %d", o, f.leasesTaken(), taken)
			}
			after := f.journalFiles()
			for name := range *before.Load() {
				if !after[name] {
					t.Errorf("%s unlinked after the promise at %q", name, at)
				}
			}
			if renames.Load() > 2 { // the release frame and the seal it rolls
				t.Errorf("%d publications after the promise at %q", renames.Load(), at)
			}
		}
		f.write(1)
		waitObservation(t, n, func(o DeliveryObservation) bool { // no send may be cut, see setOffline
			last := nextSeq(f.src) - 1
			return o.Converged && len(o.Lag) == 2 && o.Lag[0].Through == last && o.Lag[1].Through == last
		})
		if err := n.Close(); err != nil {
			t.Fatal(err)
		}
		f.disk.step.Store(nil)
		f.wantUsable(t, crash)
		return reached
	})
}

func (f *gcFixture) leasesTaken() (n int) {
	f.leases.set(func(l *gcLeases) { n = l.taken })
	return n
}

// The reviewer's probe: the floor closes the authority while the pass gathers
// its evidence. Nothing is written or unlinked, and the pass says why.
func TestRetentionPromiseDuringEvidence(t *testing.T) {
	f := newGCFixture(t, 8, 7)
	var node atomic.Pointer[Node]
	var once atomic.Bool
	started := make(chan struct{})
	f.leases.onAcquire = func(ctx context.Context) {
		if !once.CompareAndSwap(false, true) {
			return
		}
		<-started
		if err := acceptPromise(node.Load()); err != nil {
			t.Error(err)
		}
		if !errors.Is(context.Cause(ctx), errAuthorityFloor) {
			t.Errorf("the pass goes on: %v", context.Cause(ctx))
		}
	}
	n := f.start(t)
	node.Store(n)
	close(started)
	waitGC(t, n, func(o RetentionObservation) bool { return errors.Is(o.Err, errAuthorityFloor) || o.Trims > 0 })
	morePasses(t, n, 3)
	f.wantIntact("closed authority")
	if nextSeq(f.src) != 9 || f.leasesTaken() != 1 {
		t.Fatalf("next %d, %d leases", nextSeq(f.src), f.leasesTaken())
	}
}

// The check before the first unlink asks the floor itself, also when nobody
// told the pass that the floor changed.
func TestRetentionDischargeAsksFloor(t *testing.T) {
	a := testAuthorityValue()
	r, err := NewReplication(a.Sequencer, nil)
	if err != nil {
		t.Fatal(err)
	}
	floor := &toggleFloor{}
	if err := r.Authorizer().SetPromiseFloor(floor); err != nil {
		t.Fatal(err)
	}
	if err := r.Install(a); err != nil {
		t.Fatal(err)
	}
	g := &gcTrim{g: &retentionGC{repl: r}, authority: a, generation: r.generation}
	discharge := g.config(nil, retention.StreamGrant{}, 0, nil, nil).Discharge
	if _, err := discharge.Undischarged(context.Background(), record.NormalRef{}); err != nil {
		t.Fatal(err)
	}
	floor.closed.Store(true)
	if _, err := discharge.Undischarged(context.Background(), record.NormalRef{}); !errors.Is(err, errAuthorityFloor) {
		t.Fatalf("closed authority before the first unlink: %v", err)
	}
}

type toggleFloor struct{ closed atomic.Bool }

func (f *toggleFloor) Closed(record.NormalAuthority) error {
	if f.closed.Load() {
		return promise.ErrClosed
	}
	return nil
}
