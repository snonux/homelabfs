package normalnode

import (
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/retention"
)

// Tasks ll5 and 8l5, after R1b and R3 of REVIEW-8l5-1.md: a stream whose first frames found no
// room is asked for again, and a release that no pass will end gives its room back.

// R1b, with trims off, as today. C is at what it keeps when B begins a new stream, as every start
// of a daemon does. C refuses the first frame, rightly. Then C has room, and B writes nothing more.
//
// C must get the stream all the same: it asks B once to start it again. It writes one checkpoint
// for that, and then asks no more.
func TestANewStreamThatFoundNoRoomIsAskedForAgain(t *testing.T) {
	c := newCatchUpWorld(t, 8500)
	free, room := c.lowNode(roleC)
	free.Store(room.kept())
	c.openAll()
	c.write(roleB, 2)
	s := c.own(roleB).Stream()
	at := func(m int) uint64 { return c.svc[m].current().receiver.Status(s).Through }
	c.until("B's frames at A", func() bool { return at(roleA) >= 2 })
	for range 50 {
		c.tick()
	}
	if at(roleC) != 0 || c.svc[roleC].current().trims != nil {
		t.Fatalf("C has B's to %d", at(roleC))
	}
	wrote := c.own(roleC).Next()
	free.Store(1 << 40)
	for n := 0; n < 300 && at(roleC) < 2; n++ {
		c.tick()
	}
	if at(roleC) < 2 {
		t.Fatalf("with room C has B's to %d of 2", at(roleC))
	}
	for range 100 {
		c.tick()
	}
	// For each stream that was refused, one checkpoint that says "nothing yet", to ask with, and
	// one for its frames; then nobody asks or writes any more.
	asked, quietC, quietB := c.own(roleC).Next()-wrote, c.own(roleC).Next(), c.own(roleB).Next()
	for range 300 {
		c.tick()
	}
	t.Logf("C wrote %d frames to ask and to confirm", asked)
	if asked > 6 || c.own(roleC).Next() != quietC || c.own(roleB).Next() != quietB {
		t.Errorf("C wrote %d frames, and then %d more; B %d more", asked, c.own(roleC).Next()-quietC, c.own(roleB).Next()-quietB)
	}
	if st := c.svc[roleC].current().receiver.Status(s); st.CheckpointThrough != 2 || st.Pending {
		t.Errorf("C's copy: %+v", st)
	}
}

// R1b between two low nodes. B and C are low, each with a release that waits. B is restarted, so
// its journal is a new one, and the release for its stream of before is written anew into it. C
// refuses the first frames of that journal while it is low, then frees itself.
//
// B's trim must end too, without a further frame of B, which a node below its floor is not granted.
func TestARestartBetweenTwoLowNodesEnds(t *testing.T) {
	w := newTrimWorld(t, 8510)
	disks := map[int]*fullDisk{}
	for _, m := range []int{roleB, roleC} {
		disks[m] = w.fullDisk(m, 0)
		disks[m].free.Store(int64(disks[m].room.slot + uint64(copiedCheckpoint)*smallFile - 1))
		disks[m].lowest.Store(disks[m].free.Load())
	}
	w.write(roleA, 2)
	for range 40 {
		w.tick()
	}
	before := w.kind(kindOwn)
	for _, m := range []int{roleB, roleC} {
		if p := w.passAt(m); !errors.Is(p.err, retention.ErrNotDischarged) {
			t.Fatalf("node %d: %+v", m, p)
		}
	}
	w.relaunch(true)
	setRoom(w.svc[roleB], disks[roleB].room)
	w.lookAfterRestart()
	var p gcPass
	for n := 0; n < 400 && !w.trimmed(before); n++ {
		if !w.trimmedAt(roleC) {
			w.passAt(roleC)
		}
		w.svc[roleB].trimAll(t.Context())
		p = w.pass(before)
		w.tick()
	}
	if !w.trimmedAt(roleC) {
		t.Fatal("C did not free itself")
	}
	if !w.trimmed(before) {
		t.Errorf("B's stream of before is not trimmed: %v; C has B's new stream to %d of %d", p.err,
			w.svc[roleC].current().receiver.Status(w.own(roleB).Stream()).Through, w.own(roleB).Next()-1)
	}
	for m, d := range disks {
		if d.lowest.Load() < int64(d.room.slot) {
			t.Errorf("node %d went %d bytes below its slot", m, int64(d.room.slot)-d.lowest.Load())
		}
	}
}

// R3. A release waited, and then its stream is no target of this node any more. No pass will ever
// end it.
//
// The next round over all streams forgets it, so the node begins releases again below what is
// kept. A stream that is still a target keeps what it holds.
func TestAHeldReleaseOfNoTargetIsForgotten(t *testing.T) {
	w := newTrimWorld(t, 8520)
	b := w.svc[roleB]
	gone := w.kind(kindCopy)
	gone.Journal = id(250) // a stream that was a target once
	waits := gcPass{err: retention.ErrNotDischarged, trim: retention.TrimResult{Release: record.NormalRef{Sequence: 1}}}
	b.recordTrim(gone, waits)
	b.recordTrim(gone, gcPass{}) // a pass that found nothing to trim
	if h := b.hold(); h != (trimHold{owed: 1}) {
		t.Fatalf("before the round: %+v", h)
	}
	free, room := w.lowNode(roleB)
	free.Store(room.kept())
	b.trimAll(t.Context()) // every stream that B has: none of them is the one
	if h := b.holdBut(w.kind(kindEarlier)); h.owed != 0 || h.unknown {
		t.Fatalf("after a round the stream that is no target still holds: %+v", h)
	}
	// Each in its turn, still at what is kept, in the order of a round: the one that a round
	// began comes first, and the others wait for it.
	for _, kind := range []int{kindEarlier, kindCopy, kindOwn} {
		w.finish(w.kind(kind))
	}
	if h := b.hold(); h != (trimHold{}) {
		t.Errorf("at the end: %+v", h)
	}
}

// R3. A refusal for another release names the stream whose release holds the room, so that the
// operator knows which trim to look at.
func TestARefusalNamesTheStreamThatHolds(t *testing.T) {
	w := newTrimWorld(t, 8530)
	free, room := w.lowNode(roleB)
	free.Store(room.kept())
	first := w.kind(kindEarlier)
	if p := w.pass(first); !errors.Is(p.err, retention.ErrNotDischarged) {
		t.Fatalf("the first release: %+v", p)
	}
	p := w.pass(w.kind(kindOwn))
	if !errors.Is(p.err, ErrWriteFloor) || !strings.Contains(p.err.Error(), "another release of this node waits") {
		t.Fatalf("the second: %v", p.err)
	}
	if !strings.Contains(p.err.Error(), first.Journal.String()) || strings.Contains(p.err.Error(), w.kind(kindOwn).Journal.String()) {
		t.Errorf("the refusal does not name journal %s alone: %v", first.Journal, p.err)
	}
}
