package fsservice

import (
	"context"
	"testing"
	"time"
)

// The pace of a pass of the prefix check. These tests run whole passes by a clock of their own,
// which only a wait moves on, so an hour takes no time and no number here depends on the machine.

// handClock is a passClock that stands until somebody waits. After a wait it is late by what
// delay says, as a process is that gets no processor.
type handClock struct {
	at    time.Time
	delay func(waited time.Time) time.Duration
	reads []time.Time // when each piece was read
}

func (c *handClock) clock() passClock {
	return passClock{
		now: func() time.Time { return c.at },
		until: func(ctx context.Context, at time.Time) error {
			if at.After(c.at) {
				c.at = at
			}
			if c.delay != nil {
				c.at = c.at.Add(c.delay(c.at))
			}
			return ctx.Err()
		},
	}
}

// pace is a pace of n pieces that starts now.
func (c *handClock) pace(s *Service, n int64) *passPace {
	p := &passPace{s: s, clock: c.clock(), end: c.at.Add(s.config.PrefixCheck.Pass), last: c.at}
	p.plan(n)
	return p
}

// take reads n pieces and notes when.
func (c *handClock) take(t *testing.T, p *passPace, n int) {
	t.Helper()
	for range n {
		if err := p.before(t.Context()); err != nil {
			t.Fatal(err)
		}
		c.reads = append(c.reads, c.at)
	}
}

// closest is the smallest time between two reads.
func (c *handClock) closest() time.Duration {
	gap := time.Duration(1<<63 - 1)
	for i := 1; i < len(c.reads); i++ {
		gap = min(gap, c.reads[i].Sub(c.reads[i-1]))
	}
	return gap
}

var paceStart = time.Unix(1_000_000, 0)

func paceService(pass, busy time.Duration) *Service {
	s := &Service{queue: make(chan command, 1)}
	s.config.PrefixCheck = PrefixCheck{Pass: pass, BusyInterval: busy, PieceBytes: 1}
	return s
}

// On time the pieces are spread evenly: the first one interval after the start, the last at the end.
func TestPassPaceIsEven(t *testing.T) {
	for _, n := range []int64{1, 2, 7, 300, 16384} { // the last needs 18 ms a piece, less than BusyInterval
		c := &handClock{at: paceStart}
		c.take(t, c.pace(paceService(5*time.Minute, 100*time.Millisecond), n), int(n))
		interval := 5 * time.Minute / time.Duration(n)
		for k, at := range c.reads {
			want := time.Duration(k+1) * 5 * time.Minute / time.Duration(n)
			if d := at.Sub(paceStart) - want; d.Abs() > time.Duration(n) { // a nanosecond for each division
				t.Fatalf("%d pieces: piece %d after %v, want %v", n, k+1, at.Sub(paceStart), want)
			}
		}
		if first := c.reads[0].Sub(paceStart); first < interval {
			t.Fatalf("%d pieces: the first after %v, interval %v", n, first, interval)
		}
	}
}

// A pass that was held up spreads the rest over the time that is left, and never reads two pieces
// closer than BusyInterval to catch up, on an idle volume too: between two commits of one client it is
// idle.
func TestPassPaceLateReadsNoBurst(t *testing.T) {
	const pass, busy = 5 * time.Minute, 100 * time.Millisecond
	for _, x := range []struct {
		name    string
		held    time.Duration // the delay at the 10th of 100 pieces, due after 30 s
		end     time.Duration // of the pass
		closest time.Duration
	}{
		{"time left", 2 * time.Minute, pass, 150 * time.Second / 90},
		{"hardly time left", 4*time.Minute + 29*time.Second, pass + 8*time.Second, busy},
		{"no time left", 10 * time.Minute, 10*time.Minute + 30*time.Second + 90*busy, busy},
	} {
		t.Run(x.name, func(t *testing.T) {
			c := &handClock{at: paceStart}
			n := 0
			c.delay = func(time.Time) time.Duration {
				if n++; n == 10 {
					return x.held
				}
				return 0
			}
			c.take(t, c.pace(paceService(pass, busy), 100), 100)
			if end := c.at.Sub(paceStart); (end - x.end).Abs() > time.Microsecond {
				t.Errorf("the pass took %v, want %v", end, x.end)
			}
			if gap := c.closest(); (gap - x.closest).Abs() > time.Microsecond {
				t.Errorf("two reads only %v apart, want %v", gap, x.closest)
			}
		})
	}
}

// A journal so large that a pass has to read faster than BusyInterval does so also when late, but no
// faster than a pass of its size does from the start.
func TestPassPaceOfALargeJournal(t *testing.T) {
	const pass, busy, n = time.Minute, 100 * time.Millisecond, 6000
	c := &handClock{at: paceStart}
	waits := 0
	c.delay = func(time.Time) time.Duration {
		if waits++; waits == n/2 {
			return pass
		}
		return 0
	}
	c.take(t, c.pace(paceService(pass, busy), n), n)
	if gap := c.closest(); gap < pass/n-time.Microsecond {
		t.Errorf("two reads only %v apart, want at least %v", gap, pass/n)
	}
	if end := c.at.Sub(paceStart); end > 2*pass+time.Millisecond {
		t.Errorf("the pass took %v, want its period and the delay", end)
	}
}

// Under a load that never pauses a piece is read every BusyInterval, or when it is due if that is
// later: the guaranteed share, and no more.
func TestPassPaceUnderLoad(t *testing.T) {
	const busy = 100 * time.Millisecond
	for _, x := range []struct {
		pass time.Duration
		n    int64
	}{{time.Minute, 6000}, {time.Minute, 60}} {
		s := paceService(x.pass, busy)
		s.tail.busy.Add(1)
		c := &handClock{at: paceStart}
		c.take(t, c.pace(s, x.n), int(x.n))
		if end, limit := c.at.Sub(paceStart), max(x.pass, time.Duration(x.n)*busy)+busy; end > limit {
			t.Errorf("%d pieces in %v under load, want at most %v", x.n, end, limit)
		}
		if gap := c.closest(); gap < busy {
			t.Errorf("%d pieces: two reads only %v apart under load", x.n, gap)
		}
		if got := s.tail.shares.Load(); got != x.n {
			t.Errorf("%d of %d pieces counted as read under load", got, x.n)
		}
	}
}

// The open segment can grow up to the moment when the pass comes to it. What it grew then is read by the end
// of the period if BusyInterval allows, else right after it: late by one BusyInterval for each new piece at
// most.
func TestPassPaceGrowsLate(t *testing.T) {
	const pass, busy, planned, grown = 5 * time.Minute, 100 * time.Millisecond, 100, 16
	c := &handClock{at: paceStart}
	p := c.pace(paceService(pass, busy), planned)
	c.take(t, p, planned-1) // three seconds are left
	p.plan(grown)
	c.take(t, p, grown)
	if end := c.at.Sub(paceStart); (end - pass).Abs() > time.Microsecond {
		t.Errorf("grown with 3 s left: the pass took %v, want %v", end, pass)
	}
	p = c.pace(paceService(pass, busy), planned)
	start := c.at
	c.take(t, p, planned) // nothing is left
	p.plan(grown)
	c.reads = c.reads[:0]
	c.take(t, p, grown)
	if end := c.at.Sub(start); end > pass+grown*busy {
		t.Errorf("grown at the end: the pass took %v, want at most %v", end, pass+grown*busy)
	}
	if gap := c.closest(); gap < busy {
		t.Errorf("two reads only %v apart", gap)
	}
}
