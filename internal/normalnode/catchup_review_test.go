package normalnode

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/transport"
)

// Findings of the durability review of gb5 (REVIEW-gb5.md): F1, F3
// and the rules that no test noticed.

// B's copy of C's stream loses a frame that B confirmed in its last lifetime.
// The next lifetime writes another journal, but reads the old one and says so.
// TestRetentionServeLostCopy of the daemon has the way back.
func TestCatchUpReportsLostCopyAfterRelaunch(t *testing.T) {
	w := newTrimWorld(t, 360)
	s := w.kind(kindCopy)
	if err := w.svc[roleB].Close(); err != nil {
		t.Fatal(err)
	}
	if err := w.disks[roleB].Simulator.Unlink(t.Context(), copyFrame(s, trimFrames)); err != nil {
		t.Fatal(err)
	}
	w.relaunch(false)
	if want := fmt.Sprintf("ends at %d, but this node confirmed %d", trimFrames-1, trimFrames); !w.reported(roleB, want) {
		t.Fatalf("no report %q in %q", want, w.reports[roleB])
	}
}

// A write into B's copy was cut off (task 9d5, U1). B's next lifetime sets it aside, but
// not if one of its earlier journals does not open: what B confirmed is not known then.
func TestCatchUpCutCopyNeedsEveryEarlierJournal(t *testing.T) {
	for i, known := range []bool{true, false} {
		w := newTrimWorld(t, 370+uint64(i))
		s := w.kind(kindCopy)
		src, err := w.svc[roleB].current().receiver.Copy(s)
		if err != nil {
			t.Fatal(err)
		}
		if err := w.svc[roleB].Close(); err != nil {
			t.Fatal(err)
		}
		disk, cut := w.disks[roleB].Simulator, copyFrame(s, src.Next())
		f, err := disk.Open(t.Context(), cut, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			_, err = f.WriteAt(t.Context(), ownFrame(t, s, src.Next())[:150], 0)
		}
		if err == nil && !known {
			err = disk.Unlink(t.Context(), fmt.Sprintf("%s/s%020d.hfsn", segment.OriginDirectory(w.earlier), 2))
		}
		if err != nil {
			t.Fatal(err)
		}
		w.relaunch(false)
		if got := w.reported(roleB, "copy cut short: "); got != known {
			t.Fatalf("every journal known %v, set aside %v: %q", known, got, w.reports[roleB])
		}
		if _, err := disk.Stat(t.Context(), cut); (err == nil) == known {
			t.Fatalf("every journal known %v, the cut frame: %v", known, err)
		}
	}
}

func copyFrame(s record.OriginStream, n uint64) string {
	return fmt.Sprintf("%s/s%020d.hfsn", copyDirectory(s), n)
}

func copyDirectory(s record.OriginStream) string {
	return "replica-v3" + segment.OriginDirectory(s)[len("origin-v3"):]
}

func (c *catchUpWorld) bulkFrom(at, from int) *transport.Conn {
	tr := c.svc[at].transport
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if r := tr.served[c.w.nodes[from].launch.Node]; r != nil {
		return r.conn
	}
	return nil
}

// B's copy of C's stream is full. Once a trim has made room it goes on, on the
// same bulk connection, although C sent the missing frames already and writes
// more meanwhile (F3).
func TestCappedCopyGoesOnAfterTrim(t *testing.T) {
	limits := trimLimits
	limits.Instances = 3
	w := newTrimWorldWith(t, 361, limits)
	s, room := w.kind(kindCopy), uint64(3*limits.Instance.Segments)
	w.write(roleC, 300)
	w.await("a full copy", func() bool {
		st := w.svc[roleB].current().receiver.Status(s)
		return st.State == receiver.StateCapped && st.Through == room
	})
	conn := w.bulkFrom(roleB, roleC)
	w.finish(s)
	last := uint64(trimFrames + 300)
	w.until("the rest of C's stream", func() bool {
		if last < trimFrames+310 {
			w.write(roleC, 1)
			last++
		}
		return w.svc[roleB].current().receiver.Status(s).Through >= last
	})
	if got := w.bulkFrom(roleB, roleC); got != conn {
		t.Fatal("the copy needed a new connection")
	}
}

// lockHeld makes every step of B's disk that match accepts check that B's own
// stream is locked, and returns how many did.
func (w *trimWorld) lockHeld(match string) (steps func() int) {
	own, n := w.own(roleB), 0
	var mu sync.Mutex
	step := func(op string) error {
		if !strings.HasPrefix(op, match) {
			return nil
		}
		mu.Lock()
		defer mu.Unlock()
		n++
		if own.lock.TryLock() {
			own.lock.Unlock()
			w.w.t.Errorf("%q without the lock of the own stream", op)
		}
		return nil
	}
	w.disks[roleB].step.Store(&step)
	return func() int { mu.Lock(); defer mu.Unlock(); return n }
}

// A role that appends must not meet a checkpoint, which takes the next position
// of the same stream.
func TestCheckpointHoldsOwnLock(t *testing.T) {
	w := newTrimWorld(t, 362)
	s := w.own(roleC).Stream()
	w.write(roleC, 1)
	w.await("the frame at B", func() bool { return w.svc[roleB].current().receiver.Status(s).Through > trimFrames })
	steps := w.lockHeld("syncdir " + segment.OriginDirectory(w.own(roleB).Stream()))
	w.await("a checkpoint", func() bool { w.svc[roleB].step(t.Context()); return steps() > 0 })
}

// The trim of a copy holds the own stream's lock to its end: its release frame
// goes there, and no checkpoint may name the copy meanwhile.
func TestCopyTrimHoldsOwnLock(t *testing.T) {
	w := newTrimWorld(t, 363)
	s := w.kind(kindCopy)
	steps := w.lockHeld("unlink " + copyDirectory(s))
	w.finish(s)
	if steps() == 0 {
		t.Fatal("no unlink was seen")
	}
}

// heldLeases blocks a pass while it takes its lease.
type heldLeases struct{ taking, let chan struct{} }

func (l heldLeases) Acquire(context.Context, record.UUID) (RetentionLease, error) {
	l.taking <- struct{}{}
	<-l.let
	return nil, errInjected
}

// The end of a round waits for its passes: the next round opens the same copies.
func TestRoundEndWaitsForTrims(t *testing.T) {
	w := newTrimWorld(t, 364)
	svc, held := w.svc[roleB], heldLeases{make(chan struct{}, len(w.streams)), make(chan struct{})}
	svc.current().trims.o.Leases = held
	var pass sync.WaitGroup
	pass.Go(func() { svc.trimAll(t.Context()) })
	<-held.taking
	ended := make(chan error, 1)
	go func() { ended <- svc.end() }()
	select {
	case err := <-ended:
		t.Errorf("the round ended during a pass: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(held.let)
	pass.Wait()
	if !t.Failed() {
		if err := <-ended; err != nil {
			t.Fatal(err)
		}
	}
}

// The own stream holds room back for releases before the first pass.
func TestReserveBeforeTrims(t *testing.T) {
	w := newTrimWorld(t, 365)
	if r := w.own(roleB).Reserve(); r.Withheld == 0 {
		t.Fatalf("no reserve: %+v", r)
	}
}

// Without the promise floor a pass that hangs would keep a replaced authority.
func TestCatchUpRetentionNeedsPromiseFloor(t *testing.T) {
	w := newTrimWorld(t, 366)
	n := &Node{repl: w.w.nodes[roleB].r, carrier: w.carriers[roleB]}
	o := w.svc[roleB].o
	if svc, err := n.StartCatchUp(o); err == nil || !strings.Contains(err.Error(), "promise floor") {
		t.Errorf("retention without the promise floor: %v", err)
		if svc != nil {
			_ = svc.Close()
		}
	}
}

// A node that the authority permits nothing (it is outside S, runs another
// launch, or a promise closed the authority) writes no checkpoint and starts no
// round.
func TestCatchUpNeedsPermission(t *testing.T) {
	w := newTrimWorld(t, 367)
	svc, s := w.svc[roleB], w.own(roleC).Stream()
	w.write(roleC, 1)
	w.await("the frame at B", func() bool { return svc.current().receiver.Status(s).Through > trimFrames })
	launch, next := svc.self, w.own(roleB).Next()
	svc.self.Incarnation = id(77) // a launch that the authority does not permit
	time.Sleep(2 * svc.o.Interval)
	svc.step(t.Context())
	if n := w.own(roleB).Next(); n != next {
		t.Fatalf("a checkpoint without permission: %d after %d", n, next)
	}
	if err := svc.end(); err != nil {
		t.Fatal(err)
	}
	svc.step(t.Context())
	if svc.current() != nil {
		t.Fatal("a round without permission")
	}
	svc.self = launch
}

// A copy that did not reopen after its trim may still need what lies in the
// spool, so nothing is retired there in this lifetime any more.
func TestFailedReopenKeepsSpool(t *testing.T) {
	w := newTrimWorld(t, 368)
	s := w.kind(kindCopy)
	var once sync.Once
	step := func(op string) error {
		if strings.HasPrefix(op, "unlink "+copyDirectory(s)) {
			once.Do(func() { // the reopen finds a hole
				if err := w.disks[roleB].Simulator.Unlink(t.Context(), copyFrame(s, trimFrames-1)); err != nil {
					t.Error(err)
				}
			})
		}
		return nil
	}
	w.disks[roleB].step.Store(&step)
	r := w.svc[roleB].current().receiver
	w.until("the failed reopen", func() bool {
		if p := w.pass(s); p.stop != nil {
			t.Fatal(p.stop)
		}
		_, err := r.CopyEvidence(s)
		return errors.Is(err, receiver.ErrCopyKept)
	})
	w.disks[roleB].step.Store(nil)
	name := segment.OriginSpool + "/tmp-" + id(9).String() + "-release"
	f, err := w.disks[roleB].Simulator.Open(t.Context(), name, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	w.pass(w.earlier)
	if !exists(w.disks[roleB].Simulator, name) {
		t.Fatal("a spool file was retired")
	}
}
