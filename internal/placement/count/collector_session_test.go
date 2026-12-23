package count

import (
	"errors"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// onSession is host's summary for the window ending at last, sent on session.
func (l *lab) onSession(host record.Launch, last uint64, session record.UUID) []byte {
	l.t.Helper()
	h := header(host)
	h.Session = session
	frame, _, err := l.counters[host.Node].Summarize(h, closureX, last, at(last+1, 1))
	if err != nil {
		l.t.Fatal(err)
	}
	return frame
}

// Only a summary that arrives on the host's current session counts: not one of
// an earlier session, not one of a host without a session, and not one still
// held when its session ended. One already taken stays when the session ends
// (an idle session expires every 30 s); its launch did not change.
func TestCollectorCountsOnlyTheCurrentSession(t *testing.T) {
	old, next := sessionX, uid(0x72)
	l := newLab(t)
	l.open(104)
	if _, err := l.offer(l.onSession(launchB, 104, next), 104); !errors.Is(err, ErrRejected) {
		t.Fatalf("a session that is not the host's: %v", err)
	}
	if err := l.col.SetHost(launchC, record.UUID{}); err != nil {
		t.Fatal(err)
	}
	if _, err := l.offer(l.frame(launchC, 104), 104); !errors.Is(err, ErrRejected) {
		t.Fatalf("a host without a session: %v", err)
	}
	l.mustAccept(l.frame(launchA, 104), 104)
	l.mustAccept(l.onSession(launchB, 104, old), 104)
	if err := l.col.SetHost(launchB, old); err != nil { // no change
		t.Fatal(err)
	}
	if got := l.col.Received(104); len(got) != 2 {
		t.Fatalf("received %v", got)
	}
	early := l.onSession(launchB, 105, old)
	if v, err := l.col.Offer(early, at(106, -4), l.mono); v != Held || err != nil {
		t.Fatalf("held: %v %v", v, err)
	}
	if err := l.col.SetHost(launchB, next); err != nil {
		t.Fatal(err)
	}
	if _, err := l.offer(l.onSession(launchB, 104, old), 104); !errors.Is(err, ErrRejected) {
		t.Fatalf("a later summary of the ended session: %v", err)
	}
	if got := l.col.Received(104); !slices.Equal(got, []record.UUID{launchA.Node, launchB.Node}) {
		t.Fatalf("received %v", got)
	}
	// B's first summary was refused above: a chain gap, not a missing host.
	if r := l.close(104); r.Causes[launchB.Node] != CauseChainGap || r.Causes[launchC.Node] != CauseMissing {
		t.Fatalf("round %+v", r)
	}
	l.open(105)
	if got := l.col.Received(105); len(got) != 0 {
		t.Fatalf("a held summary of an ended session joined: %v", got)
	}
	if err := l.col.SetHost(record.Launch{Node: uid(0x49), Incarnation: uid(0x59)}, next); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a host outside S: %v", err)
	}
}

// A closed round is final: a later session change does not touch it, and a
// new launch drops what the old one had in the round still open.
func TestCollectorNewLaunchDropsTheOldOnesSummary(t *testing.T) {
	l := newLab(t)
	l.open(104)
	for _, h := range []record.Launch{launchA, launchB, launchC} {
		l.mustAccept(l.frame(h, 104), 104)
	}
	if err := l.col.SetHost(launchB2, sessionX); err != nil {
		t.Fatal(err)
	}
	if r := l.close(104); r.Complete || r.Causes[launchB.Node] != CauseMissing {
		t.Fatalf("the old launch's summary counted: %+v", r)
	}
	if got := l.col.Received(104); got != nil {
		t.Fatalf("a closed round reports %v", got)
	}
}

// A host's early summaries are held within a bound.
func TestCollectorHoldsFewSummariesPerHost(t *testing.T) {
	l := newLab(t)
	l.open(104)
	for i := range 4 {
		v, err := l.col.Offer(l.frame(launchB, 105), at(106, -1), l.mono)
		if held := err == nil && v == Held; held != (i < 2) {
			t.Fatalf("early summary %d: %v %v", i, v, err)
		}
	}
	if v, err := l.col.Offer(l.frame(launchC, 105), at(106, -1), l.mono+time.Second); v != Held || err != nil {
		t.Fatalf("another host: %v %v", v, err)
	}
	l.open(105)
	if r := l.close(105); r.Causes[launchB.Node]&CauseDuplicate == 0 || r.Causes[launchC.Node] != 0 {
		t.Fatalf("causes %v", r.Causes)
	}
}
