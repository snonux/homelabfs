package normalnode

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/retention"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Attacks of the review of hb5-floor-trim (REVIEW-hb5-floor.md): a trim's frames below what
// the write floor keeps. The tests named ...Shows... pass today and describe a gap.

// lowNode gives node m a disk that says what the test sets.
func (c *catchUpWorld) lowNode(m int) (free *atomic.Uint64, room *diskRoom) {
	free = &atomic.Uint64{}
	free.Store(1 << 40)
	room = newDiskRoom(func(context.Context) (vfs.Space, error) { return vfs.Space{Free: free.Load()}, nil }, simLimits)
	c.svc[m].roles.room = room
	return free, room
}

// With trims off nothing may go below what is kept: no trim ever gives the room back. B took the
// checkpoints that A writes about C's frames, which it knew by their kind alone (T1, closed).
func TestReviewCopiesStayUpWithTrimsOff(t *testing.T) {
	c := newCatchUpWorld(t, 7100)
	free, room := c.lowNode(roleB)
	c.openAll()
	c.write(roleC, 2)
	c.until("the first frames", func() bool { return c.through(roleC, roleB) >= 2 && c.through(roleC, roleA) >= 2 })
	if c.svc[roleB].current().trims != nil || c.own(roleA).Reserve().Withheld+c.own(roleB).Reserve().Withheld != 0 {
		t.Fatal("trims are on")
	}
	copied := func() uint64 { return c.svc[roleB].current().receiver.Status(c.own(roleA).Stream()).Through }
	c.write(roleA, 1) // checkpoints alone are not sent; an owed frame takes them along
	// Only up to the owed frame: a checkpoint that A writes after it stays at A until the next one.
	owed := c.own(roleA).Next() - 1
	c.until("A's first frames at B", func() bool { return copied() >= owed })
	free.Store(room.kept())
	before := copied()
	const writes = 10
	for range writes {
		n := c.own(roleC).Next()
		c.write(roleC, 1)
		c.until("A has it", func() bool { return c.through(roleC, roleA) >= n })
	}
	c.write(roleA, 1)
	for range 50 {
		c.tick()
	}
	took := copied() - before
	t.Logf("B took %d frames of A below what it keeps, with trims off", took)
	if took != 0 {
		t.Error("nothing gives that room back")
	}
	free.Store(1 << 40)
	c.until("the rest with room", func() bool { return copied() >= before+writes })
}

// B is low and lacks ordinary frames of A and C. It can take no release of theirs, but it trims
// its own streams: those releases go to nodes with room, and nothing waits for the frames that it lacks.
//
// So does its copy of C's stream: A has confirmed more of it than B has, and what B cannot compare
// with a frame of its own counts as unknown. A's checkpoint before that says enough, and B keeps it
// (T2, closed).
func TestReviewALowNodeFreesItself(t *testing.T) {
	for kind := range trimKinds {
		t.Run(fmt.Sprint(kind), func(t *testing.T) {
			t.Parallel()
			w := newTrimWorld(t, 7110+uint64(kind))
			free, room := w.lowNode(roleB)
			free.Store(room.kept())
			w.write(roleA, 3)
			w.write(roleC, 3)
			for range 20 {
				w.tick()
			}
			for _, m := range []int{roleA, roleC} {
				if st := w.svc[roleB].current().receiver.Status(w.own(m).Stream()); st.Through >= w.own(m).Next()-1 {
					t.Fatalf("B has all of node %d: %+v", m, st)
				}
			}
			s := w.kind(kind)
			var p gcPass
			passes := func() {
				for n := 0; n < 200 && !w.trimmed(s); n++ {
					p = w.pass(s)
					w.tick()
				}
			}
			passes()
			if !w.trimmed(s) {
				t.Errorf("err %v, blocked %v, undischarged %+v; A on B's stream %+v, C %+v, B's end %d", p.err, p.blocked, p.trim.Undischarged,
					w.svc[roleA].current().receiver.Status(w.own(roleB).Stream()), w.svc[roleC].current().receiver.Status(w.own(roleB).Stream()), w.own(roleB).Next())
			}
		})
	}
}

// C is low and lacks an ordinary frame of B, so B's trims wait for C, whatever B has. This
// is what the text calls open. With a node C that trims for itself (above) it ends.
func TestReviewShowsAnOrdinaryFrameHoldsUpTheOthersTrims(t *testing.T) {
	w := newTrimWorld(t, 7120)
	free, room := w.lowNode(roleC)
	free.Store(room.kept())
	w.write(roleB, 1)
	s := w.own(roleB).Stream()
	for range 50 {
		w.tick()
		w.pass(s)
	}
	if w.trimmed(s) {
		t.Error("closed: turn this test round")
	}
	free.Store(1 << 40)
	w.finish(s)
}

// Trims of all kinds, flushes, copies, writes, looks at the state and a stop, all at once, with
// a disk that comes and goes. Nothing hangs, and with room every trim ends.
func TestReviewReleaseRoomLockOrder(t *testing.T) {
	w := newTrimWorld(t, 7130)
	free, room := w.lowNode(roleB)
	limit := room.slot + uint64(ownRelease)*smallFile
	trims := room.slot + uint64(copiedCheckpoint)*smallFile // here all goes that a trim waits for
	// The writes fill no further instance, so one release for each stream falls due in all. The
	// disk is low until one was refused, else chance decides whether any is.
	free.Store(limit - 1)
	first, err := w.manifest(t.Context()) // now, while B has every frame
	if err != nil {
		t.Fatal(err)
	}
	w.published = &first
	b := w.svc[roleB]
	end := time.Now().Add(3 * time.Second)
	var all sync.WaitGroup
	var refused, passes atomic.Int64
	loop := func(do func(n int)) {
		all.Go(func() {
			for n := 0; time.Now().Before(end); n++ {
				do(n)
			}
		})
	}
	streams := []record.OriginStream{w.kind(kindOwn), w.kind(kindEarlier), w.kind(kindCopy)}
	loop(func(n int) {
		if n%6 == 0 { // a new checkpoint, so that each stream gets a new release
			m, err := w.manifest(t.Context())
			if err != nil {
				return // C or B writes just now
			}
			m.Checkpoint[0], m.Checkpoint[1] = byte(n), byte(n>>8)
			w.published = &m
		}
		p := w.pass(streams[n%len(streams)])
		if passes.Add(1); errors.Is(p.err, ErrWriteFloor) {
			refused.Add(1)
		}
		if p.stop != nil {
			t.Errorf("%+v", p)
		}
	})
	loop(func(int) { w.tick() })
	loop(func(n int) {
		if n < 40 {
			w.write(roleB, 1)
			w.write(roleC, 1)
		}
		time.Sleep(10 * time.Millisecond)
	})
	loop(func(int) {
		b.current().receiver.Status(streams[kindCopy])
		b.RetentionObservation()
		time.Sleep(time.Millisecond)
	})
	loop(func(n int) {
		if refused.Load() > 0 {
			free.Store([]uint64{limit - 1, limit - 1, trims, 1 << 40}[n%4])
		}
		time.Sleep(3 * time.Millisecond)
	})
	done := make(chan struct{})
	go func() { all.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(gcWait):
		t.Fatal("something hangs")
	}
	t.Logf("%d passes, %d without room", passes.Load(), refused.Load())
	if refused.Load() == 0 {
		t.Error("no release was refused")
	}
	free.Store(1 << 40)
	for _, s := range streams {
		w.finish(s)
	}
	// A stop while the question of a release hangs waits for the disk, and no longer.
	hung, answer := make(chan struct{}), make(chan struct{})
	var once sync.Once
	asked := b.releaseRoom(b.current())
	b.roles.room = newDiskRoom(func(context.Context) (vfs.Space, error) {
		once.Do(func() { close(hung) })
		<-answer
		return vfs.Space{Free: 1 << 40}, nil
	}, simLimits)
	wrote := make(chan error, 1)
	go func() {
		wrote <- w.own(roleB).Exclusive(context.Background(), func() error {
			return asked(gcTarget{stream: streams[kindOwn]}, func() error { return nil })
		})
	}()
	<-hung
	closed := make(chan error, 1)
	go func() { closed <- b.Close() }()
	time.Sleep(50 * time.Millisecond)
	close(answer)
	for _, c := range []chan error{wrote, closed} {
		select {
		case err := <-c:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(gcWait):
			t.Fatal("the stop hangs after the disk answered")
		}
	}
}

// Every single step of a release fails once with a full disk, from its spool on. Either the own
// stream goes on, with no file left in the spool and no gap, or it says that it is closed.
func TestReviewAReleaseFailsAtEachStep(t *testing.T) {
	var closed []string
	for at := 1; ; at++ {
		w := newTrimWorld(t, 7200+uint64(at))
		s, n, failed := w.own(roleB), 0, ""
		step := func(op string) error {
			if n == 0 && !strings.Contains(op, segment.OriginSpool) {
				return nil // before the release
			}
			if n++; n == at {
				failed = op
				return syscall.ENOSPC
			}
			return nil
		}
		w.disks[roleB].step.Store(&step)
		before := s.Next()
		p := w.pass(s.Stream())
		w.disks[roleB].step.Store(nil)
		if failed == "" {
			if !errors.Is(p.err, retention.ErrNotDischarged) {
				t.Fatalf("%+v", p)
			}
			break
		}
		if s.Err() != nil {
			closed = append(closed, failed)
			if p.stop == nil {
				t.Errorf("%q closed the stream, and the trims go on: %+v", failed, p)
			}
			continue
		}
		left, err := journalFiles(t.Context(), w.disks[roleB].Simulator, segment.OriginSpool)
		if err != nil || len(left) != 0 || s.Next() != before {
			t.Errorf("%q: spool %v, %v, frames %d to %d", failed, left, err, before, s.Next())
		}
		w.write(roleB, 1)
		w.finish(s.Stream())
	}
	t.Logf("closes the stream: %q", closed)
	if slices.ContainsFunc(closed, func(op string) bool { return strings.HasPrefix(op, "create") || op == "write" }) {
		t.Error("a full disk before the rename closed the stream")
	}
}
