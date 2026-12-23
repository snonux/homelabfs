package count

import (
	"errors"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
)

type lab struct {
	t        *testing.T
	col      *Collector
	counters map[record.UUID]*Counter
	launches map[record.UUID]record.Launch
	mono     time.Duration
}

func newLab(t *testing.T) *lab {
	col, err := NewCollector(launchA, authority, closureX, members, []record.Launch{launchA, launchB, launchC})
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range []record.Launch{launchB, launchC} {
		if err := col.SetHost(h, sessionX); err != nil {
			t.Fatal(err)
		}
	}
	l := &lab{t: t, col: col, counters: map[record.UUID]*Counter{}, launches: map[record.UUID]record.Launch{}}
	for _, h := range []record.Launch{launchA, launchB, launchC} {
		l.counters[h.Node] = newCounter(t, h, 100, Config{})
		l.launches[h.Node] = h
	}
	return l
}

// demand charges n fresh requests from host's own domain into bucket.
func (l *lab) demand(host record.Launch, bucket uint64, n int) {
	c := l.counters[host.Node]
	for i := 0; i < n; i++ {
		serial := bucket*1000 + uint64(i) + 1
		chargeOne(l.t, c, domainOf(host), serial, bucket, volA)
	}
}

func (l *lab) frame(host record.Launch, last uint64) []byte {
	f, _ := summarize(l.t, l.counters[host.Node], l.launches[host.Node], last)
	return f
}

func (l *lab) open(last uint64) {
	l.t.Helper()
	l.mono += 2 * time.Minute // past the previous round's deadline
	if err := l.col.Open(last, at(last+1, 0), l.mono); err != nil {
		l.t.Fatalf("open %d: %v", last, err)
	}
}

func (l *lab) offer(frame []byte, last uint64) (Verdict, error) {
	return l.col.Offer(frame, at(last+1, 2), l.mono+time.Second)
}

func (l *lab) mustAccept(frame []byte, last uint64) {
	l.t.Helper()
	if v, err := l.offer(frame, last); err != nil || v != Accepted {
		l.t.Fatalf("offer: %v %v", v, err)
	}
}

func (l *lab) close(last uint64) Round {
	l.t.Helper()
	r, err := l.col.Close(last, l.mono+CollectionDeadline)
	if err != nil {
		l.t.Fatalf("close %d: %v", last, err)
	}
	return r
}

func (l *lab) fullRound(last uint64) Round {
	l.open(last)
	for _, h := range []record.Launch{launchA, launchB, launchC} {
		l.mustAccept(l.frame(h, last), last)
	}
	return l.close(last)
}

func countOf(r Round, node record.UUID) uint64 {
	for _, c := range r.Counts {
		if c.Node == node {
			return c.Requests
		}
	}
	return 0
}

func TestCollectorCompleteRound(t *testing.T) {
	l := newLab(t)
	l.demand(launchA, 100, 3)
	l.demand(launchB, 101, 5)
	l.demand(launchB, 104, 1)
	r := l.fullRound(104)
	if !r.Complete || r.Round != 1 || r.Last != 104 || len(r.Summaries) != 3 {
		t.Fatalf("round = %+v", r)
	}
	if countOf(r, launchA.Node) != 3 || countOf(r, launchB.Node) != 6 || countOf(r, launchC.Node) != 0 {
		t.Fatalf("counts = %+v", r.Counts)
	}
	r = l.fullRound(105)
	if !r.Complete || r.Round != 2 || countOf(r, launchA.Node) != 0 || countOf(r, launchB.Node) != 6 {
		t.Fatalf("second round = %+v", r)
	}
}

func TestCollectorRejectsReplayAndNonIncreasingSerial(t *testing.T) {
	l := newLab(t)
	l.open(104)
	f := l.frame(launchB, 104)
	l.mustAccept(f, 104)
	if _, err := l.offer(f, 104); !errors.Is(err, ErrRejected) {
		t.Fatalf("replay: %v", err)
	}
	l.mustAccept(l.frame(launchA, 104), 104)
	l.mustAccept(l.frame(launchC, 104), 104)
	r := l.close(104)
	if !r.Complete {
		t.Fatalf("a rejected replay spoiled the round: %+v", r)
	}
	// The old frame replayed into the next round is still rejected.
	l.open(105)
	if _, err := l.offer(f, 105); !errors.Is(err, ErrRejected) {
		t.Fatalf("replay into next round: %v", err)
	}
}

func TestCollectorRejectsOldIncarnationAndForeignAuthority(t *testing.T) {
	l := newLab(t)
	l.open(104)
	old := newCounter(t, launchB2, 100, Config{})
	f, _ := summarize(t, old, launchB2, 104)
	if _, err := l.offer(f, 104); !errors.Is(err, ErrRejected) {
		t.Fatalf("launch not installed: %v", err)
	}
	h := header(launchB)
	h.Authority = hashOf(0xa2)
	f, _, err := l.counters[launchB.Node].Summarize(h, closureX, 104, at(105, 1))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.offer(f, 104); !errors.Is(err, ErrRejected) {
		t.Fatalf("foreign authority: %v", err)
	}
	if _, err := l.offer([]byte("garbage"), 104); !errors.Is(err, ErrRejected) {
		t.Fatalf("malformed: %v", err)
	}
	// Installing B's new launch makes the old one stale.
	if err := l.col.SetHost(launchB2, sessionX); err != nil {
		t.Fatal(err)
	}
	if _, err := l.offer(l.frame(launchB, 104), 104); !errors.Is(err, ErrRejected) {
		t.Fatalf("superseded launch: %v", err)
	}
}

func TestCollectorFutureHoldAndLate(t *testing.T) {
	l := newLab(t)
	l.open(104)
	far := l.frame(launchB, 106)
	if _, err := l.offer(far, 104); !errors.Is(err, ErrRejected) {
		t.Fatalf("far future: %v", err)
	}
	// Last == open+1 arriving early is future; within 5 s of the next
	// round's opening it is held.
	c := newCounter(t, launchC, 100, Config{})
	next, _ := summarize(t, c, launchC, 105)
	if _, err := l.col.Offer(next, at(106, -6), l.mono); !errors.Is(err, ErrRejected) {
		t.Fatalf("early next: %v", err)
	}
	l.counters[launchC.Node] = newCounter(t, launchC, 100, Config{})
	next = l.frame(launchC, 105)
	if v, err := l.col.Offer(next, at(106, -4), l.mono); err != nil || v != Held {
		t.Fatalf("held: %v %v", v, err)
	}
	// A frame after the deadline is late.
	if _, err := l.col.Offer(l.frame(launchA, 104), at(105, 95), l.mono+CollectionDeadline+time.Second); !errors.Is(err, ErrRejected) {
		t.Fatalf("late: %v", err)
	}
	r := l.close(104)
	if r.Complete || r.Causes[launchA.Node]&CauseMissing == 0 {
		t.Fatalf("round with late and missing hosts = %+v", r)
	}
	l.open(105)
	l.mustAccept(l.frame(launchA, 105), 105)
	l.mustAccept(l.frame(launchB, 105), 105)
	r = l.close(105)
	if r.Causes[launchC.Node] != 0 {
		t.Fatalf("held summary not accepted on open: %+v", r)
	}
}

func TestCollectorClockSkewMakesRoundIncomplete(t *testing.T) {
	l := newLab(t)
	l.open(104)
	l.mustAccept(l.frame(launchA, 104), 104)
	l.mustAccept(l.frame(launchC, 104), 104)
	// B's Sent is at(105,1); received 7 s later by the collector's clock.
	f := l.frame(launchB, 104)
	if v, err := l.col.Offer(f, at(105, 8), l.mono+time.Second); err != nil || v != Accepted {
		t.Fatalf("skewed: %v %v", v, err)
	}
	r := l.close(104)
	if r.Complete || r.Causes[launchB.Node] != CauseClock {
		t.Fatalf("round = %+v", r)
	}
}

func TestCollectorChainGapCostsOneRound(t *testing.T) {
	l := newLab(t)
	if r := l.fullRound(104); !r.Complete {
		t.Fatalf("base round = %+v", r)
	}
	// B's summary for 105 is dropped on the way.
	l.open(105)
	l.mustAccept(l.frame(launchA, 105), 105)
	l.frame(launchB, 105)
	l.mustAccept(l.frame(launchC, 105), 105)
	if r := l.close(105); r.Complete || r.Causes[launchB.Node] != CauseMissing {
		t.Fatalf("dropped = %+v", r)
	}
	r := l.fullRound(106)
	if r.Complete || r.Causes[launchB.Node] != CauseChainGap {
		t.Fatalf("rebase round = %+v", r)
	}
	if r := l.fullRound(107); !r.Complete {
		t.Fatalf("after rebase = %+v", r)
	}
}

func TestCollectorReporterRestart(t *testing.T) {
	l := newLab(t)
	if r := l.fullRound(104); !r.Complete {
		t.Fatal("base round incomplete")
	}
	// B restarts in bucket 105 without a checkpoint: its counters reset.
	if err := l.col.SetHost(launchB2, sessionX); err != nil {
		t.Fatal(err)
	}
	c, err := NewCounter(launchB2, []record.UUID{domainB}, at(105, 30), Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Register(closureX, members); err != nil {
		t.Fatal(err)
	}
	l.counters[launchB.Node], l.launches[launchB.Node] = c, launchB2
	for last := uint64(105); last <= 110; last++ {
		r := l.fullRound(last)
		if r.Complete != (last >= 110) {
			t.Fatalf("round %d complete=%v causes=%v", last, r.Complete, r.Causes)
		}
	}
}

func TestCollectorContinuedChainsAcrossLaunch(t *testing.T) {
	l := newLab(t)
	l.open(104)
	fb := l.frame(launchB, 104)
	l.mustAccept(fb, 104)
	l.mustAccept(l.frame(launchA, 104), 104)
	l.mustAccept(l.frame(launchC, 104), 104)
	l.close(104)
	if err := l.col.SetHost(launchB2, sessionX); err != nil {
		t.Fatal(err)
	}
	c := newCounter(t, launchB2, 100, Config{})
	if err := c.Continue(closureX, Continuation{Predecessor: launchB, Previous: frameHash(fb), Serial: 1, Started: 100}); err != nil {
		t.Fatal(err)
	}
	l.counters[launchB.Node], l.launches[launchB.Node] = c, launchB2
	if r := l.fullRound(105); !r.Complete {
		t.Fatalf("continued round = %+v", r)
	}
}

func TestCollectorDuplicateHostSummary(t *testing.T) {
	l := newLab(t)
	l.open(104)
	l.mustAccept(l.frame(launchA, 104), 104)
	l.mustAccept(l.frame(launchB, 104), 104)
	l.mustAccept(l.frame(launchB, 104), 104) // a second, higher-serial summary for the same window
	l.mustAccept(l.frame(launchC, 104), 104)
	if r := l.close(104); r.Complete || r.Causes[launchB.Node]&CauseDuplicate == 0 {
		t.Fatalf("round = %+v", r)
	}
}

func TestCollectorRoundLifecycle(t *testing.T) {
	l := newLab(t)
	if err := l.col.Open(104, at(105, -1), 0); err == nil {
		t.Fatal("opened before the window end")
	}
	l.open(104)
	if err := l.col.Open(104, at(105, 0), l.mono); err == nil {
		t.Fatal("reopened a round")
	}
	if _, err := l.col.Close(104, l.mono+CollectionDeadline-1); err == nil {
		t.Fatal("closed before the deadline")
	}
	l.close(104)
	if _, err := l.col.Close(104, l.mono+CollectionDeadline); err == nil {
		t.Fatal("round consumed twice")
	}
	if _, err := l.offer(l.frame(launchB, 103), 104); !errors.Is(err, ErrRejected) {
		t.Fatal("summary for a never-opened older round accepted")
	}
}
