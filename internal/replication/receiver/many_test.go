package receiver

import (
	"context"
	"os"
	"slices"
	"strconv"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// manyCopies is a receiver on a trimmed own stream with copies of n journals of
// one other node, each with one frame that has no checkpoint yet.
func manyCopies(t *testing.T, n int) (*lab, []record.OriginStream) {
	t.Helper()
	l := newLab(t, segment.OriginLimits{})
	own, err := segment.OpenRollingOriginSource(t.Context(), l.sim, ownStream(), l.limit)
	if err != nil {
		t.Fatal(err)
	}
	if err := own.ReserveRelease(t.Context(), []record.UUID{origins[0]}); err != nil {
		t.Fatal(err)
	}
	l.step = 0
	l.own = own
	l.rcv, err = Open(t.Context(), Config{Backend: l.sim, Self: l.self, Authority: authority(), Volume: id(2), Own: own, OwnStream: ownStream(), Interval: time.Second, Now: l.now, CheckpointLoan: true})
	if err != nil {
		t.Fatal(err)
	}
	streams := make([]record.OriginStream, n)
	for i := range streams {
		f := newForeign(t, origins[0])
		f.stream.Journal = record.UUID{0: 1, 14: byte(i >> 8), 15: byte(i)}
		l.ingest(f.next())
		streams[i] = f.stream
	}
	return l, streams
}

// What a Flush costs with many copies: the first one, which writes a checkpoint
// of each, and one that has nothing to do. MANY_COPIES=4000 is the end of an epoch.
func TestFlushTimes(t *testing.T) {
	n, err := strconv.Atoi(os.Getenv("MANY_COPIES"))
	if err != nil {
		n = 200
	}
	l, streams := manyCopies(t, n)
	for _, what := range []string{"first", "idle"} {
		l.advance(time.Minute)
		start, longest := time.Now(), time.Duration(0)
		if err := l.rcv.FlushIn(t.Context(), func(turn func() error) error {
			held := time.Now()
			defer func() { longest = max(longest, time.Since(held)) }()
			return turn()
		}); err != nil {
			t.Fatal(err)
		}
		t.Logf("%d copies, %s Flush: %v, longest turn %v", n, what, time.Since(start).Round(time.Microsecond), longest.Round(time.Microsecond))
	}
	if i := slices.IndexFunc(streams, func(s record.OriginStream) bool { return l.rcv.Status(s).CheckpointThrough != 1 }); i >= 0 {
		t.Fatalf("copy %d has no checkpoint: %+v", i, l.rcv.Status(streams[i]))
	}
}

// A pass over many copies lets go of the own stream between its turns, writes no
// more than turnWork checkpoints in one, and still covers every copy once.
func TestFlushTakesTurns(t *testing.T) {
	const n = 3*turnWork + 5
	l, streams := manyCopies(t, n)
	turns, late := 0, newForeign(t, origins[1])
	err := l.rcv.FlushIn(t.Context(), func(turn func() error) error {
		before := l.own.Next()
		if err := turn(); err != nil {
			return err
		}
		if wrote := l.own.Next() - before; wrote > turnWork+1 { // the stream's first frame opens it
			t.Fatalf("turn %d wrote %d frames", turns, wrote)
		}
		turns++
		l.ingest(late.next()) // it waits for r.mu, and is not of this pass
		return nil
	})
	if err != nil || turns != 4 {
		t.Fatalf("%v after %d turns", err, turns)
	}
	for i, s := range streams {
		if got := l.checkpointsOf(s); len(got) != 1 {
			t.Fatalf("copy %d has checkpoints at %v", i, got)
		}
	}
	if st := l.rcv.Status(late.stream); !st.Pending || len(l.checkpointsOf(late.stream)) != 0 {
		t.Fatalf("a copy that began during the pass is not left to the next: %+v", st)
	}
}

// A pass that ends early loses nothing: what it did not reach stays pending.
func TestFlushEndsBetweenTurns(t *testing.T) {
	l, streams := manyCopies(t, 2*turnWork)
	stop, turns := context.Canceled, 0
	err := l.rcv.FlushIn(t.Context(), func(turn func() error) error {
		if turns++; turns > 1 {
			return stop
		}
		return turn()
	})
	pending := 0
	for _, s := range streams {
		if l.rcv.Status(s).Pending {
			pending++
		}
	}
	if err != stop || pending != turnWork {
		t.Fatalf("%v, %d pending", err, pending)
	}
	l.flush()
	for i, s := range streams {
		if got := l.checkpointsOf(s); len(got) != 1 {
			t.Fatalf("copy %d has checkpoints at %v", i, got)
		}
	}
}

// A pass with nothing to write reads the room of the own stream once, not once per
// copy: that allocates for each.
func TestIdleFlushReadsTheRoomOnce(t *testing.T) {
	const n = 200
	l, _ := manyCopies(t, n)
	l.flush()
	l.advance(time.Minute)
	next := l.own.Next()
	if got := testing.AllocsPerRun(5, func() { l.flush() }); got >= n/2 || l.own.Next() != next {
		t.Fatalf("%v allocations, %d frames written", got, l.own.Next()-next)
	}
}

// A checkpoint that makes the own stream full stops those behind it in the same
// turn that no trim waits for: they would use up held-back room.
func TestTurnSeesTheRoomItUsed(t *testing.T) {
	for last := 32; last < 128; last++ { // the budget of an instance, 4, is not what blocks
		l := newLab(t, segment.OriginLimits{Instance: segment.Limits{Segments: 32, Bytes: 1 << 20}, Instances: 4})
		l.mustKeep(l.sim, true)
		pair := []*foreign{newForeign(t, origins[0]), newForeign(t, origins[1])}
		one := func() {
			for _, f := range pair {
				l.ingest(f.next())
			}
		}
		one()
		l.flush()
		fillOwn(t, l, last)
		one()
		l.flush() // both checkpoints are near the end now
		if l.own.Reserve().Full {
			break
		}
		one()
		before, blocked := l.own.Next(), 0
		l.flush()
		for _, f := range pair {
			if l.rcv.Status(f.stream).Blocked {
				blocked++
			}
		}
		if wrote := l.own.Next() - before; wrote == 1 && blocked == 1 {
			return
		}
	}
	t.Fatal("the second checkpoint was always written")
}
