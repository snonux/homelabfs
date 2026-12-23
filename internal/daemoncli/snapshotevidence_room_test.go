package daemoncli

import (
	"fmt"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/snapshot/barrier"
)

// 2c5: A's journal is full at some record of the barrier. The bound of its
// stream grows from the first that takes the writes until the barrier
// completes, and a few writes more move where an instance ends, so each kind
// of record is refused in turn. Until then A never reports the set as captured,
// nothing on disk is lost, and the next pair, with a stream of its own, ends it.
func TestSnapshotEvidenceFullJournal(t *testing.T) {
	refused := map[string]int{} // by what A had recorded
	for more := range evidenceLimits.Instance.Segments {
		for bound := 3; !fullJournal(t, more, bound, refused); bound++ {
			if bound > 30 {
				t.Fatalf("no bound lets the barrier complete; refused after %v", refused)
			}
		}
	}
	t.Logf("refused after %v", refused)
	for _, last := range []string{"none", "REQUESTED", "CUT", "acks", "all acks"} {
		if refused[last] == 0 {
			t.Errorf("no record was refused after %s", last)
		}
	}
}

// fullJournal reports whether the barrier completed with bound instances.
func fullJournal(t *testing.T, more, bound int, refused map[string]int) bool {
	t.Helper()
	e := newEvidenceCluster(t, bound)
	defer e.stop()
	names, fits := e.fits(more)
	if !fits {
		return false
	}
	e.deliver(0, 0)
	s, before := e.set(0x51), e.journals()
	e.short(1000, 1000)
	restores := func() {
		t.Helper()
		target, _, err := s.restored(0)
		if err != nil {
			t.Fatal(err)
		}
		s.compare(target, names, len(e.data))
	}
	if s.tried() {
		restores()
		return true
	}
	last, acks := "none", len(s.records(0).acks)
	if p := e.bookPhases(0, s.id); len(p) > 0 {
		last = p[len(p)-1]
	}
	if acks > 0 {
		last = "acks"
	}
	if acks == len(e.allow.Entries) {
		last = "all acks"
	}
	refused[last]++
	s.unusable(0)
	e.kept(before)
	e.again(0, 1)
	r, err := e.status(0, s.id)
	switch {
	case last == "all acks" && err == nil && r.Status.Phase == "RELEASED":
		restores() // B had decided, only A's record had no room: the set is complete
	case err == nil && r.Status.Phase == "ABORTED" && r.Status.Pinned == (last != "REQUESTED"), last == "none" && r.Refusal == barrier.RefuseUnknownSet:
		s.unusable(0)
	default:
		t.Fatalf("bound %d, after %s, the next pair: %+v %+v %v", bound, last, r, r.Status, err)
	}
	e.kept(before)
	return false
}

// fits makes two writes and more, and reports whether A's stream had room.
func (e *evidenceCluster) fits(more int) (map[string]string, bool) {
	e.t.Helper()
	e.patience = 500 * time.Millisecond
	names := map[string]string{}
	for i := range 2 + more {
		name := fmt.Sprint("link-", i)
		names[name] = "text of " + name
		if e.link(0, 1+i%2, name, names[name]) != nil {
			return nil, false
		}
	}
	return names, true
}

// tried runs the barrier as far as it goes and reports whether it captured.
func (s *evidenceSet) tried() bool {
	t, e := s.e.t, s.e
	t.Helper()
	for {
		r, err := e.request(0, s.id, e.auth)
		if err == nil {
			break
		}
		if r.Refusal != barrier.RefuseStepRunning {
			return false
		}
		time.Sleep(5 * time.Millisecond)
	}
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		r, err := e.status(0, s.id)
		switch {
		case err != nil:
		case r.Status.Outcome != nil:
			return *r.Status.Outcome == "CAPTURED"
		case r.Status.Phase == "HELD":
			for _, x := range e.allow.Entries {
				if _, done := s.entries[x.Dataset]; !done && s.ack(x) != nil {
					break
				}
			}
		}
	}
	return false
}
