package normalnode

import (
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/retention"
)

// Review of 8l5-asks-again b01ac111 (REVIEW-8l5-2.md): CatchUp.roomAgain, which opens an empty
// copy and writes the checkpoint "nothing yet" for a stream whose first frames found no room,
// and CatchUp.looked, which forgets the release of a stream that is no target. The first acts
// with trims off on every node with a write floor, so it comes first.

// refusedAtC brings C to what it keeps, has B write k frames that C refuses, and returns B's
// stream and how far C's copy of it goes.
func refusedAtC(t *testing.T, c *catchUpWorld, k int) (record.OriginStream, func() uint64, func(uint64)) {
	t.Helper()
	free, room := c.lowNode(roleC)
	free.Store(room.kept())
	c.openAll()
	c.write(roleB, k)
	s := c.own(roleB).Stream()
	at := func() uint64 { return c.svc[roleC].current().receiver.Status(s).Through }
	c.until("B's frames at A", func() bool { return c.svc[roleA].current().receiver.Status(s).Through >= uint64(k) })
	for range 50 {
		c.tick()
	}
	return s, at, free.Store
}

// zeros counts the checkpoints "nothing yet" among what this lifetime of m wrote last for each
// stream.
func zeros(t *testing.T, c *catchUpWorld, m int) (n int) {
	t.Helper()
	cks, err := c.svc[m].current().receiver.Checkpoints()
	if err != nil {
		t.Fatal(err)
	}
	for _, ck := range cks {
		if ck.Last.Sequence == 0 {
			n++
		}
	}
	return n
}

// Trims off. While C is at what it keeps, it opens no copy and writes nothing, however long.
// With room it opens the empty copy. That copy is one in the lists, and nothing rests on it: it
// holds no frame, no trim may take it, and its checkpoint names no frame. B owes C every frame
// as before, and A, which hears C's checkpoint too, learns nothing that it could trim or
// acknowledge with. Then the frames come, and the copy is like any other.
func TestReview2AnEmptyCopyConfirmsNothing(t *testing.T) {
	c := newCatchUpWorld(t, 8600)
	s, at, free := refusedAtC(t, c, 3)
	rc := c.svc[roleC]
	rcv := rc.current().receiver
	wrote := c.own(roleC).Next()
	for range 200 {
		c.tick()
	}
	if st := rcv.Status(s); st != (receiver.Status{}) || slices.Contains(rcv.Copies(), s) || c.own(roleC).Next() != wrote {
		t.Fatalf("without room: %+v, %d frames written", st, c.own(roleC).Next()-wrote)
	}
	extentBefore, errBefore := rc.CopyExtent(t.Context(), s)
	leftBefore := rc.JournalsLeft(s.Volume).Streams

	free(1 << 40)
	for range 2 { // the second time it is open already
		if !rc.roomAgain(t.Context(), rc.current(), s) {
			t.Fatal("with room the copy is not opened")
		}
	}
	st := rcv.Status(s)
	if st.State != receiver.StateOK || st.Through != 0 || st.CheckpointThrough != 0 || !st.Pending {
		t.Fatalf("the empty copy: %+v", st)
	}
	if !slices.Contains(rcv.Copies(), s) {
		t.Fatal("the empty copy is not in the list")
	}
	if _, err := rcv.CopyEvidence(s); !errors.Is(err, receiver.ErrCopyKept) {
		t.Errorf("a trim may take the empty copy: %v", err)
	}
	if err := rcv.Holds(t.Context(), record.NormalRef{Stream: s, Sequence: 1}); !errors.Is(err, receiver.ErrNotYet) {
		t.Errorf("the empty copy holds frame 1: %v", err)
	}
	if refused := rcv.Refused(); slices.ContainsFunc(refused, func(f receiver.RefusedCopy) bool { return f.Stream == s }) {
		t.Errorf("the empty copy is refused: %v", refused)
	}
	extent, err := rc.CopyExtent(t.Context(), s)
	t.Logf("CopyExtent before: %d, %v; with the empty copy: %d, %v; streams left %d, then %d", extentBefore, errBefore, extent, err, leftBefore, rc.JournalsLeft(s.Volume).Streams)
	if extent != 0 || errBefore == nil {
		t.Errorf("extent %d (%v), before %v", extent, err, errBefore)
	}

	// The checkpoint, before B has answered it.
	if err := rc.current().flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	cks, err := rcv.Checkpoints()
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(cks, func(ck receiver.Checkpoint) bool { return ck.Stream == s })
	if i < 0 {
		t.Fatal("no checkpoint of the empty copy")
	}
	r, err := record.DecodeNormal(cks[i].Frame)
	if err != nil {
		t.Fatal(err)
	}
	f, err := receiver.ValidateCheckpoint(r)
	if err != nil || f.Durable != 0 || cks[i].Last != (record.NormalRef{}) || r.Creator != c.w.nodes[roleC].launch {
		t.Fatalf("the checkpoint: %+v, last %+v, %v", f, cks[i].Last, err)
	}
	// One frame, and one more that opens C's own stream if C never wrote before.
	if n := c.own(roleC).Next() - wrote; n > 2 || zeros(t, c, roleC) != 1 {
		t.Errorf("C wrote %d frames for the empty copy, %d say nothing yet", n, zeros(t, c, roleC))
	}
	if got := c.through(roleB, roleC); got != 0 {
		t.Errorf("B counts %d of its frames as C's", got)
	}

	for n := 0; n < 300 && at() < 3; n++ {
		c.tick()
		// While C has less than all, nobody may read more out of its checkpoint than it has.
		for _, m := range []int{roleA, roleB} {
			if ck := c.svc[m].transport.table.checkpoint(c.w.nodes[roleC].launch, s); ck != nil {
				cr, err := record.DecodeNormal(ck)
				if err != nil {
					t.Fatal(err)
				}
				if cf, _ := receiver.ValidateCheckpoint(cr); cf.Durable > at() {
					t.Fatalf("node %d reads %d out of C's checkpoint, C has %d", m, cf.Durable, at())
				}
			}
		}
	}
	for range 100 {
		c.tick()
	}
	if st := rcv.Status(s); st.Through != 3 || st.CheckpointThrough != 3 || st.Pending || c.through(roleB, roleC) != 3 {
		t.Errorf("at the end: %+v, B counts %d", st, c.through(roleB, roleC))
	}
	if _, err := rcv.CopyEvidence(s); err != nil {
		t.Errorf("the copy with its frames: %v", err)
	}
}

// Trims off. Room that comes and goes before the first frame was taken: the disk says "room"
// and "none" in turn, each round. C writes the checkpoint "nothing yet" once and no more, and
// when the room stays it has the stream.
func TestReview2RoomThatComesAndGoes(t *testing.T) {
	c := newCatchUpWorld(t, 8610)
	s, at, free := refusedAtC(t, c, 2)
	kept := c.svc[roleC].roles.room.kept()
	wrote, wroteB := c.own(roleC).Next(), c.own(roleB).Next()
	for n := range 300 {
		free(kept)
		if n%2 == 0 {
			free(1 << 40)
		}
		c.tick()
	}
	free(kept)
	for range 50 {
		c.tick()
	}
	low := c.own(roleC).Next() - wrote
	free(1 << 40)
	for n := 0; n < 400 && at() < 2; n++ {
		c.tick()
	}
	for range 100 {
		c.tick()
	}
	quiet := c.own(roleC).Next()
	for range 200 {
		c.tick()
	}
	t.Logf("C wrote %d frames while the room came and went, %d in all; it has B's to %d", low, quiet-wrote, at())
	// B's one frame is its checkpoint of C's own stream, which C began with its question.
	if at() != 2 || quiet-wrote > 8 || c.own(roleC).Next() != quiet || c.own(roleB).Next() > wroteB+2 {
		t.Errorf("C has B's to %d of 2 and wrote %d frames, then %d more; B wrote %d", at(), quiet-wrote, c.own(roleC).Next()-quiet, c.own(roleB).Next()-wroteB)
	}
	if st := c.svc[roleC].current().receiver.Status(s); st.State != receiver.StateOK || st.Pending {
		t.Errorf("C's copy: %+v", st)
	}
}

// Trims off. Many streams at once: forty journals of B, of none of which C has a frame, have
// room again in one round, on a disk that counts every frame and has just the room that is
// asked for. Each takes a checkpoint in C's own stream. The disk does not go below what is kept.
func TestReview2ManyStreamsAtOnce(t *testing.T) {
	c := newCatchUpWorld(t, 8620)
	c.openAll()
	c.tick()
	d := c.fullDisk(roleC, 0)
	rc := c.svc[roleC]
	need := int64(d.room.kept() + d.room.slot)
	for !d.room.sparesAgain(t.Context()) {
		need += smallFile
		d.free.Store(need)
	}
	d.lowest.Store(need)
	wrote := c.own(roleC).Next()
	opened := 0
	for n := range 40 {
		s := c.own(roleB).Stream()
		s.Journal = id(byte(100 + n))
		if rc.roomAgain(t.Context(), rc.current(), s) {
			opened++
		}
	}
	for range 30 {
		rc.step(t.Context())
	}
	frames := c.own(roleC).Next() - wrote
	t.Logf("%d of 40 copies opened with %d small files above what is kept; %d checkpoints written, %d say nothing yet; lowest %d small files above what is kept",
		opened, (need-int64(d.room.kept()))/smallFile, frames, zeros(t, c, roleC), (d.lowest.Load()-int64(d.room.kept()))/smallFile)
	if d.lowest.Load() < int64(d.room.kept()) {
		t.Errorf("C went %d bytes below what it keeps", int64(d.room.kept())-d.lowest.Load())
	}
	// One more opens C's own stream.
	if frames > 41 || opened != 40 {
		t.Errorf("%d frames for 40 streams, %d opened", frames, opened)
	}
}

// A restart between the open and the checkpoint, and one between the checkpoint and the first
// frame, with and without a crash. B opens the empty copy of a journal of A and is restarted.
// The next lifetime finds the empty copy or none, and at most the checkpoint "nothing yet" of
// the lifetime before. It says no more than it has at any time, takes the frames when they
// come, and confirms them.
func TestReview2ARestartAroundTheCheckpoint(t *testing.T) {
	for _, crash := range []bool{false, true} {
		for _, written := range []bool{false, true} {
			w := newTrimWorld(t, 8630)
			s := w.own(roleA).Stream()
			s.Journal = id(252)
			b := w.svc[roleB]
			if !b.roomAgain(t.Context(), b.current(), s) {
				t.Fatal("not opened")
			}
			if written {
				if err := b.current().flush(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			w.relaunch(crash)
			b = w.svc[roleB]
			found := b.current().receiver.Status(s)
			wrote := w.own(roleB).Next()
			sane := func() receiver.Status {
				st := b.current().receiver.Status(s)
				if st.CheckpointThrough > st.Through || st.State > receiver.StateOK {
					t.Fatalf("crash %v, written %v: %+v", crash, written, st)
				}
				return st
			}
			for range 40 {
				w.tick()
				sane()
			}
			idle := w.own(roleB).Next() - wrote
			for n := uint64(1); n <= 3; n++ {
				rep, err := b.current().receiver.Ingest(t.Context(), s.Origin, ownFrame(t, s, n))
				if err != nil || rep.Action != receiver.Appended {
					t.Fatalf("crash %v, written %v: frame %d: %+v, %v", crash, written, n, rep, err)
				}
				sane()
			}
			for range 40 {
				w.tick()
				sane()
			}
			st := sane()
			t.Logf("crash %v, checkpoint written %v: the next lifetime found %+v and wrote %d frames before any came; at the end %+v", crash, written, found, idle, st)
			if st.Through != 3 || st.CheckpointThrough != 3 || st.Pending {
				t.Errorf("crash %v, written %v: at the end %+v", crash, written, st)
			}
			if _, err := b.current().receiver.CopyEvidence(s); err != nil {
				t.Errorf("crash %v, written %v: %v", crash, written, err)
			}
		}
	}
}

// looked forgets the release of a stream that is no target. One of a stream that still is a
// target, and that no pass of the round ended, must stay: its two files come.
func TestReview2ATargetKeepsItsRelease(t *testing.T) {
	w := newTrimWorld(t, 8640)
	b := w.svc[roleB]
	waits := gcPass{err: retention.ErrNotDischarged, trim: retention.TrimResult{Release: record.NormalRef{Sequence: 1}}}
	gone := w.kind(kindCopy)
	gone.Journal = id(251)
	for _, s := range []record.OriginStream{w.kind(kindOwn), w.kind(kindEarlier), w.kind(kindCopy), gone} {
		b.recordTrim(s, waits)
	}
	if h := b.hold(); h.owed != 4 || !h.helps {
		t.Fatalf("before: %+v", h)
	}
	b.looked(nil) // trims begin anew: nothing is forgotten
	if h := b.hold(); h.owed != 4 {
		t.Errorf("after looked(nil): %+v", h)
	}
	b.looked(b.current().targets())
	b.trimMu.Lock()
	var left []record.OriginStream
	for s := range b.releases {
		left = append(left, s)
	}
	b.trimMu.Unlock()
	if len(left) != 3 || slices.Contains(left, gone) {
		t.Errorf("after a round: %d releases are held, the one of no target among them: %v", len(left), slices.Contains(left, gone))
	}
	if by := b.heldBy(w.kind(kindOwn)); by == "" || b.heldBy(gone) == "" {
		t.Errorf("heldBy: %q", by)
	}
	b.looked([]gcTarget{}) // a round over no stream at all
	if h := b.hold(); h.owed != 0 || h.unknown {
		t.Errorf("after a round over nothing: %+v", h)
	}
}

// Ground for the rule "After a restart" that is written and not built (a creator that is asked
// sends its stream to its last frame). Shows today's state, trims off: C only copies, so behind
// the frame that opens its stream there are only checkpoints, which it does not owe (D7). A and
// B have none of them, however many C writes, and a question changes nothing. So "to its last
// frame" is, for a node like C, every checkpoint of its lifetime; and a copy of such frames
// makes no checkpoint due at the node that takes it, which is built already.
func TestReview2ShowsWhatACreatorDoesNotOwe(t *testing.T) {
	c := newCatchUpWorld(t, 8650)
	c.openAll()
	for range 12 {
		c.write(roleB, 1)
		want := c.own(roleB).Next() - 1
		c.until("B's frame at C, confirmed", func() bool {
			return c.svc[roleC].current().receiver.Status(c.own(roleB).Stream()).CheckpointThrough >= want
		})
	}
	for range 100 {
		c.tick()
	}
	ofC := c.own(roleC).Stream()
	last := c.own(roleC).Next() - 1
	atA, atB := c.svc[roleA].current().receiver.Status(ofC), c.svc[roleB].current().receiver.Status(ofC)
	o, _ := c.svc[roleC].DeliveryObservation()
	t.Logf("C wrote %d frames; A has its stream to %d, B to %d; C's lag is converged: %v", last, atA.Through, atB.Through, o.Converged)
	if last < 12 || atA.Through > 1 || atB.Through > 1 || !o.Converged {
		t.Errorf("closed, or the ground of the rule changed: C wrote %d, A has %d, B has %d, converged %v", last, atA.Through, atB.Through, o.Converged)
	}
	if atA.Pending || atB.Pending {
		t.Errorf("a checkpoint is due for C's stream: %+v, %+v", atA, atB)
	}
}
