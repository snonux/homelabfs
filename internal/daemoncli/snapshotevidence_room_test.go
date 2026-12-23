package daemoncli

import (
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/snapshot/barrier"
)

// setFrames is the least a stream with the reserve holds back for a set:
// REQUESTED, CUT, 256 hold-acks, the end and two releases (hc5).
const setFrames = 261

// hc5: with retention's reserve A's journal refuses a set as a whole or not at
// all. Below the boundary the request is refused by name, admission stays open
// and nothing is pinned or lost; the first bound that takes the request takes
// every later record too. A few writes more move where an instance ends.
func TestSnapshotEvidenceReservedJournal(t *testing.T) {
	for more := range evidenceLimits.Instance.Segments {
		// The probe only says where to look: the daemons decide.
		taken, boundary := reservedJournal(t, more, 30, false)
		if taken || boundary*evidenceLimits.Instance.Segments < setFrames {
			t.Fatalf("%d writes more: bound 30 taken %v, the probe takes %d", more, taken, boundary)
		}
		if taken, _ := reservedJournal(t, more, boundary-1, true); taken {
			t.Fatalf("%d writes more: bound %d has no room for a set and took it", more, boundary-1)
		}
		if taken, _ := reservedJournal(t, more, boundary, false); !taken {
			t.Fatalf("%d writes more: bound %d has room for a set and refused it", more, boundary)
		}
		t.Logf("%d writes more: the first bound is %d", more, boundary)
	}
}

// reservedJournal asks for a set with bound instances and checks either
// outcome. It reports whether the request was taken and the bound from which on
// A's stream, as it was then, has room. With later the next pair, whose stream
// has one write only, completes a set within the same bound.
func reservedJournal(t *testing.T, more, bound int, later bool) (taken bool, boundary int) {
	t.Helper()
	e := newRoomCluster(t, bound, true)
	defer e.stop()
	names, fits := e.fits(more, e.patience)
	if !fits {
		t.Fatalf("bound %d: a write was not applied", bound)
	}
	e.deliver(0, 0)
	s, before := e.set(0x51), e.journals()
	boundary = e.boundary(s.id)
	ask := func() (admin.SnapshotReply, error) { return e.request(0, s.id, e.auth) }
	if r, err := retried(t, ask); err == nil {
		s.completes(names)
		e.kept(before)
		return true, boundary
	} else if r.Refusal != barrier.RefuseNoRoom {
		t.Fatalf("bound %d: %+v %v", bound, r, err)
	}
	if r, err := retried(t, ask); r.Refusal != barrier.RefuseNoRoom { // the first one broke nothing
		t.Fatalf("bound %d, again: %+v %v", bound, r, err)
	}
	s.neverBegan()
	if holds := e.serves[0].node.Replication().SnapshotHolds(); len(holds) != 0 {
		t.Fatalf("bound %d: admission is held: %v", bound, holds)
	}
	if err := e.link(0, 1, "after", "written after the refusal"); err != nil {
		t.Fatal(err)
	}
	s.unusable(0)
	e.kept(before)
	e.again(0, 1)
	s.neverBegan()
	if later {
		e.awaitAdmission(0)
		if err := e.link(0, 1, "later", "written under the next pair"); err != nil {
			t.Fatal(err)
		}
		e.deliver(0, 0)
		e.set(0x52).completes(map[string]string{"later": "written under the next pair"})
	}
	e.kept(before)
	return false, boundary
}

// completes runs the whole barrier, and restores and compares what it left.
func (s *evidenceSet) completes(names map[string]string) {
	t := s.e.t
	t.Helper()
	s.captured()
	target, _, err := s.restored(0)
	if err != nil {
		t.Fatal(err)
	}
	s.compare(target, names, len(s.e.data))
}

// neverBegan fails if A or B has a record of the set, or A a pin.
func (s *evidenceSet) neverBegan() {
	t, e := s.e.t, s.e
	t.Helper()
	if a, b := e.bookPhases(0, s.id), e.bookPhases(1, s.id); len(a)+len(b) != 0 {
		t.Fatalf("records %v, %v", a, b)
	}
	if r, err := retried(t, func() (admin.SnapshotReply, error) { return e.status(0, s.id) }); r.Refusal != barrier.RefuseUnknownSet {
		t.Fatalf("status: %+v %v", r, err)
	}
	if pins, err := e.serves[0].snapshot.Pins(); err != nil || len(pins) != 0 {
		t.Fatalf("pins %v, %v", pins, err)
	}
}

// boundary is the least number of instances with which A's own stream, as it is
// now, takes the REQUESTED of set. It asks a copy of the stream.
func (e *evidenceCluster) boundary(set record.UUID) int {
	t := e.t
	t.Helper()
	dir, stream := t.TempDir(), e.streamOf(0)
	copyTree(t, filepath.Join(e.configs[0].ControlDir, "normal-journal"), dir, false)
	disk := openRoot(t, dir)
	const most = 200
	bound := sort.Search(most, func(n int) bool {
		limits := evidenceLimits
		limits.Instances = n
		if n < 2 {
			return false // the reserve needs two
		}
		src, err := segment.OpenRollingOriginSource(t.Context(), disk, stream, limits)
		if errors.Is(err, segment.ErrLimit) {
			return false
		}
		if err == nil {
			err = src.ReserveRelease(t.Context(), []record.UUID{})
		}
		if err != nil {
			t.Fatal(err)
		}
		raw, err := record.EncodeNormal(record.NormalRecord{Stream: stream, Sequence: src.Next(), Operation: set, Creator: e.auth.Sequencer,
			Payload: record.SnapshotBarrier{Closure: e.auth.Closure, Set: set, Phase: record.SnapshotRequested, Request: record.Hash{1}, Allowlist: record.Hash{2}, Plan: record.Hash{3}, Authority: record.Hash{4}, GateMS: 1, CutMS: 1, HoldMS: 1}})
		if err != nil {
			t.Fatal(err)
		}
		err = src.Admits(raw)
		if err != nil && !errors.Is(err, segment.ErrNoRoom) {
			t.Fatal(err)
		}
		return err == nil
	})
	if bound == most {
		t.Fatalf("no bound below %d has room for a set", most)
	}
	return bound
}

// 2c5: A's journal has no reserve, as in every daemon without a retention lease
// holder, and is full at some record of the barrier. The bound of its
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
	e := newRoomCluster(t, bound, false)
	defer e.stop()
	names, fits := e.fits(more, 500*time.Millisecond)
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

// fits makes two writes and more, each within patience, and reports whether A's
// stream had room.
func (e *evidenceCluster) fits(more int, patience time.Duration) (map[string]string, bool) {
	e.t.Helper()
	e.patience = patience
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
