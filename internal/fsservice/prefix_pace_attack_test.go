package fsservice

import (
	"context"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/vfs"
)

// Attacks of the review of the pace of the prefix check (REVIEW-prefix-check-trim.md, second part). All of them run
// by handClock, so no number depends on the machine.

// promise is what docs/spec/Durability/02 says: a pass of the pieces counted at its start, what the open segment grew,
// and the time in which the process stood still.
func promise(c PrefixCheck, pieces, grown int64, stood time.Duration) time.Duration {
	return max(c.Pass, time.Duration(pieces)*c.BusyInterval) + c.BusyInterval + time.Duration(grown)*c.BusyInterval + stood
}

// Passes in which everything happens in a random order: segments fall away behind and in front of the pass, the last
// one grows until the pass comes to it, load comes and goes, also in the middle of a wait, and the process stands still. The promise of the
// spec holds, no two reads are closer than it says, and the first is not right after the start.
func TestPassPaceInEveryOrder(t *testing.T) {
	t.Parallel()
	const pass, busy = 5 * time.Minute, 100 * time.Millisecond
	late, onTime := 0, 0
	for seed := range uint64(1000) {
		r := rand.New(rand.NewPCG(seed, 1))
		s := paceService(pass, busy)
		c := &handClock{at: paceStart}
		segments := make([]int64, 1+r.IntN(12))
		var planned int64
		for i := range segments {
			segments[i] = 1 + r.Int64N([]int64{2, 16, 1000}[r.IntN(3)])
			planned += segments[i]
		}
		var stood time.Duration
		pauses, loads := r.IntN(3), r.IntN(3)
		c.delay = func(time.Time) (d time.Duration) {
			switch loads {
			case 0: // idle
			case 1:
				s.tail.busy.Store(1)
			case 2:
				s.tail.busy.Store(int32(r.IntN(2)))
			}
			if pauses > 0 && r.IntN(200) == 0 {
				d = time.Duration(r.Int64N(int64(2 * pass)))
				stood += d
			}
			return d
		}
		most, grown, last := planned, int64(0), len(segments)-1
		pace := passPace{s: s, clock: c.clock(), end: c.at.Add(pass), last: c.at}
		for i := range segments {
			if grow := r.Int64N(40); i > 0 && r.IntN(2) == 0 && segments[last] > 0 {
				segments[last] += grow
				grown += grow
			}
			if r.IntN(4) == 0 { // a trim takes the oldest ones, up to some place before or behind the pass
				for k := range r.IntN(len(segments)) {
					segments[k] = 0
				}
			}
			left := int64(0)
			for _, n := range segments[i:] {
				left += n
			}
			pace.plan(left)
			most = max(most, pace.read+left)
			c.take(t, &pace, int(segments[i]))
		}
		if len(c.reads) == 0 {
			continue
		}
		took := c.at.Sub(paceStart)
		if limit := promise(s.config.PrefixCheck, planned, grown, stood); took > limit {
			t.Fatalf("seed %d: %v, promised %v (%d pieces, %d grown, stood %v)", seed, took, limit, planned, grown, stood)
		}
		if took > pass {
			late++
		} else {
			onTime++
		}
		least := min(busy, pass/time.Duration(most))
		if gap := c.closest(); gap < least {
			t.Fatalf("seed %d: two reads %v apart, promised %v", seed, gap, least)
		}
		if first := c.reads[0].Sub(paceStart); first < least {
			t.Fatalf("seed %d: the first read after %v", seed, first)
		}
	}
	if late < 50 || onTime < 50 {
		t.Errorf("fixture: %d late, %d on time", late, onTime)
	}
}

// newPacedTail is newTrimTail with 16 pieces to a full segment and the default BusyInterval.
func newPacedTail(t *testing.T, trim bool) *trimTail {
	t.Helper()
	f := setup(t, "sim")
	x := &trimTail{fixture: f, sim: f.c.Source.(*vfs.Simulator), src: &checkedSource{Filesystem: f.c.Source}}
	f.c.Source = x.src
	f.c.Storage.Reuse, f.c.Storage.Trim = true, trim
	f.c.Storage.IntervalBytes = 8 << 10
	f.c.Segment.MaximumBytes = 4 << 10
	f.c.PrefixCheck = PrefixCheck{Pass: time.Hour, PieceBytes: 256}
	f.start()
	h := f.create(f.c.Storage.Root, "f").Handle
	x.w = func() { x.n++; f.writeCommit(h, x.n) }
	return x
}

// The same on a real volume, every third one with the trim off: at each open the test commits until a SEAL, until a trim, or does nothing. The pass ends by its
// period, reads nothing right at its start, keeps its distance, and leaves out no segment that stays.
func TestPassPaceOnAVolume(t *testing.T) {
	passes := 0
	for seed := range uint64(6) {
		r, trim := rand.New(rand.NewPCG(seed, 2)), seed%3 != 2
		x := newPacedTail(t, trim)
		x.commitUntil("four segments", func() bool { return len(x.pins()) >= 4 })
		for n := range 3 {
			began, opened := map[uint64]bool{}, map[string]bool{}
			for _, v := range x.pins() {
				began[v.First] = true
			}
			c := &handClock{at: paceStart}
			clock := c.clock()
			clock.until = func(ctx context.Context, at time.Time) error {
				if at.After(c.at) {
					c.at = at
				}
				c.reads = append(c.reads, c.at)
				return ctx.Err()
			}
			x.src.opening = func(name string) {
				opened[name] = true
				switch what := r.IntN(3); {
				case what == 0 && trim:
					at := x.removed()
					x.commitUntil("a trim", func() bool { return x.removed() > at })
				case what == 1:
					at := x.pins()
					x.commitUntil("a SEAL", func() bool { return x.pins()[len(x.pins())-1].First != at[len(at)-1].First })
				}
			}
			_, pieces := x.service.passSize()
			_, done, err := x.service.prefixPassBy(x.checker(), paceStart, clock)
			x.src.opening = nil
			if err != nil || !done {
				t.Fatalf("seed %d, pass %d: done %t, %v", seed, n, done, err)
			}
			if len(c.reads) == 0 {
				continue // the trim took every segment of the pass before it read one
			}
			passes++
			// 16 pieces of a full segment may have come when no time was left.
			if took := c.at.Sub(paceStart); took > promise(x.service.config.PrefixCheck, pieces, 4<<10/256, 0) {
				t.Errorf("seed %d, pass %d took %v", seed, n, took)
			}
			if first := c.reads[0].Sub(paceStart); first < time.Hour/time.Duration(pieces)-time.Microsecond {
				t.Errorf("seed %d, pass %d: %d pieces, the first after %v", seed, n, pieces, first)
			}
			if gap := c.closest(); gap < x.service.config.PrefixCheck.BusyInterval {
				t.Errorf("seed %d, pass %d: two reads %v apart", seed, n, gap)
			}
			for _, v := range x.pins() {
				if began[v.First] && !opened[v.Name] {
					t.Errorf("seed %d, pass %d left out %s", seed, n, v.Name)
				}
			}
		}
		x.serving("after the passes")
	}
	if passes < 9 {
		t.Errorf("fixture: only %d passes read anything", passes)
	}
}

// More pieces come out of a segment than its plan had: it grew and was renamed between the plan and the open. The rest
// follows at once after the end of the period, at the smallest distance; it is not spread over a new period.
func TestPassPaceMorePiecesThanPlanned(t *testing.T) {
	t.Parallel()
	const pass, busy = 5 * time.Minute, 100 * time.Millisecond
	for _, planned := range []int64{0, 1, 3} {
		c := &handClock{at: paceStart}
		c.take(t, c.pace(paceService(pass, busy), planned), 19)
		if took := c.at.Sub(paceStart); took < pass || took > pass+19*busy {
			t.Errorf("%d planned: %v", planned, took)
		}
		if gap := c.closest(); gap < busy {
			t.Errorf("%d planned: two reads %v apart", planned, gap)
		}
	}
}

// A period that its pieces do not fit into, down to one nanosecond: the pass ends, never reads closer than its share of the period, and
// under load it still reads one piece per BusyInterval.
func TestPassPaceShortPeriod(t *testing.T) {
	t.Parallel()
	const busy, n = 100 * time.Millisecond, 500
	for _, pass := range []time.Duration{1, time.Millisecond, time.Second, 49 * time.Second} {
		for _, load := range []int32{0, 1} {
			s := paceService(pass, busy)
			s.tail.busy.Store(load)
			c := &handClock{at: paceStart}
			c.take(t, c.pace(s, n), n)
			took := c.at.Sub(paceStart)
			if load == 0 && (took-pass).Abs() > n || load == 1 && took != n*busy {
				t.Errorf("period %v, load %d: %v", pass, load, took)
			}
		}
	}
}

// The clock jumps in the middle of a pass. Ahead: like a process that stood still, no burst. Back: the pass goes on to its end. The wall
// clock of the product cannot do either, because every time in the pass carries the monotonic reading.
func TestPassPaceClockJumps(t *testing.T) {
	t.Parallel()
	const pass, busy = 5 * time.Minute, 100 * time.Millisecond
	for _, jump := range []time.Duration{24 * time.Hour, -time.Minute, -24 * time.Hour} {
		c := &handClock{at: paceStart}
		n := 0
		c.delay = func(time.Time) time.Duration {
			if n++; n == 50 {
				return jump
			}
			return 0
		}
		c.take(t, c.pace(paceService(pass, busy), 100), 100)
		end := c.at.Sub(paceStart)
		if jump < 0 && (end-pass).Abs() > time.Microsecond || jump > 0 && end > pass+jump+50*busy {
			t.Errorf("jump %v: the pass ended at %v", jump, end)
		}
		for i, at := range c.reads[1:] {
			if gap := at.Sub(c.reads[i]); gap < busy && i != 48 {
				t.Errorf("jump %v: reads %d and %d are %v apart", jump, i+1, i+2, gap)
			}
		}
	}
	start := wallClock.now()
	for _, at := range []time.Time{start, start.Add(pass), wallClock.now()} {
		if !strings.Contains(at.String(), " m=") {
			t.Errorf("%v has no monotonic reading", at)
		}
	}
}

// Every wait wakes up a little late, as on a real machine. Where the pass has no slack (Pass / pieces at or below BusyInterval) these add
// up, one for each piece and no more.
func TestPassPaceLateWakeUpsAddUpOnce(t *testing.T) {
	t.Parallel()
	const pass, busy, wake = 5 * time.Minute, 100 * time.Millisecond, time.Millisecond
	for _, n := range []int64{100, 2900, 3000, 16384} {
		c := &handClock{at: paceStart, delay: func(time.Time) time.Duration { return wake }}
		c.take(t, c.pace(paceService(pass, busy), n), int(n))
		took := c.at.Sub(paceStart)
		t.Logf("%d pieces: %v", n, took)
		if took > pass+time.Duration(n)*wake+time.Microsecond {
			t.Errorf("%d pieces took %v", n, took)
		}
	}
}
