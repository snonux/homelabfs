package normalnode

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/retention"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of task 8l5 (8l5-low-nodes c243bab3; REVIEW-8l5-1.md): releases that wait hold their room,
// two low nodes free each other, a restart while low. A test named ...Shows... that still
// describes a gap says so; one that was closed is turned round.

// With trims off nothing changes. Every question that such a node can ask (an ordinary copy, a
// copied release in a mix, its own checkpoint, a new write) gets the answer of the code before
// 8l5, to the byte, and asks the disk as often: once. What a node holds is nothing, and stays so
// under traffic. The one new thing is a look under trimMu before each question about a copy or a
// checkpoint, which nobody holds for long; it is timed here.
func TestReviewTrimsOffNothingChanges(t *testing.T) {
	c := newCatchUpWorld(t, 8400)
	c.openAll()
	for m := range c.svc {
		c.write(m, 3)
	}
	c.until("every frame", func() bool {
		return c.through(roleC, roleB) >= 3 && c.through(roleC, roleA) >= 3 && c.through(roleB, roleA) >= 3 && c.through(roleA, roleB) >= 3
	})
	var free uint64
	asks := 0
	d := newDiskRoom(func(context.Context) (vfs.Space, error) { asks++; return vfs.Space{Free: free}, nil }, simLimits)
	d.run.Store(12345)
	for m, svc := range c.svc {
		svc.trimMu.Lock()
		on, all, waits := svc.trimsOn, svc.lookedAtAll, len(svc.releases)
		svc.trimMu.Unlock()
		if svc.hold() != (trimHold{}) || on || all || waits != 0 || svc.current().trims != nil || svc.transport.table.older != nil {
			t.Fatalf("node %d: %+v, on %v, looked %v, %d releases", m, svc.hold(), on, all, waits)
		}
		held := d.with(svc.hold())
		one := func(ask func() bool) bool {
			t.Helper()
			before := asks
			got := ask()
			if asks != before+1 {
				t.Fatalf("the disk was asked %d times", asks-before)
			}
			return got
		}
		for files := range uint64(40) {
			for _, off := range []uint64{0, 1, 2047, 2048, 2049, 70000, floorFrameDisk, smallFile - 1} {
				free = d.slot + files*smallFile + off
				for _, size := range []int{0, 1, 2048, 2049, 70000} {
					// the code of 9f30847e, written out
					ordinary := free >= d.kept()+uint64(size)+floorFrameDisk
					release := ordinary
					if size <= segment.CheckpointRoomBytes {
						release = free >= d.slot+d.run.Load()+5*smallFile
					}
					if got := one(func() bool { return held.sparesCopy(t.Context(), size, receiver.Ordinary) }); got != ordinary {
						t.Fatalf("an ordinary copy of %d bytes with %d free: %v", size, free, got)
					}
					if got := one(func() bool { return held.sparesCopy(t.Context(), size, receiver.CopiedRelease) }); got != release {
						t.Fatalf("a copied release of %d bytes with %d free: %v", size, free, got)
					}
				}
				if got := one(func() bool { return held.sparesCheckpoint(t.Context(), false) }); got != (free >= d.kept()+segment.CheckpointRoomBytes+floorFrameDisk) {
					t.Fatalf("an own checkpoint with %d free: %v", free, got)
				}
				if got := one(func() bool { return d.begin(t.Context(), 1) == nil }); got != (free >= 2*d.kept()) {
					t.Fatalf("a new write with %d free: %v", free, got)
				}
				if got := one(func() bool { return d.sparesAgain(t.Context()) }); got != (free >= d.kept()+d.slot+floorFrameDisk) {
					t.Fatalf("sending again with %d free: %v", free, got)
				}
			}
		}
	}
	svc := c.svc[roleB]
	// The quickest of many short rows: what a look costs is in each of them, and what else a loaded
	// machine did in only some.
	const rows, n = 1000, 1000
	each := time.Hour
	for range rows {
		start := time.Now()
		for range n {
			_ = svc.hold()
		}
		each = min(each, time.Since(start)/n)
	}
	t.Logf("one look at what is held: %v", each)
	if each > 2*time.Microsecond {
		t.Errorf("a look takes %v", each)
	}
}

// fullDisk is a disk of node m that counts every small file of a trim: each frame that is
// published, each intent and each anchor take one small file, and each unlinked frame gives one
// back. The counted disk of trim_hold_test.go leaves the intents and anchors out, which are the
// two files that L3 is about.
type fullDisk struct {
	free, lowest   atomic.Int64
	intents, marks atomic.Int64
	room           *diskRoom
}

func (c *catchUpWorld) fullDisk(m int, free uint64) *fullDisk {
	d := &fullDisk{}
	d.free.Store(1 << 40)
	d.room = newDiskRoom(func(context.Context) (vfs.Space, error) { return vfs.Space{Free: uint64(max(d.free.Load(), 0))}, nil }, simLimits)
	setRoom(c.svc[m], d.room)
	take := func() {
		if now := d.free.Add(-smallFile); now < d.lowest.Load() {
			d.lowest.Store(now)
		}
	}
	step := func(op string) error {
		switch {
		case frameFile.MatchString(op):
			take()
		case strings.HasPrefix(op, "create "+reclaimDirectory+"/"):
			d.intents.Add(1)
			take()
		case strings.HasPrefix(op, "create ") && strings.HasSuffix(op, "-anchor"):
			d.marks.Add(1)
			take()
		case strings.HasPrefix(op, "unlink ") && frameFile.MatchString("rename "+op[7:]):
			d.free.Add(smallFile)
		}
		return nil
	}
	c.disks[m].step.Store(&step)
	c.w.t.Cleanup(func() { c.disks[m].step.Store(nil) })
	d.free.Store(int64(free))
	d.lowest.Store(int64(free))
	return d
}

func (d *fullDisk) above() int64 { return (d.free.Load() - int64(d.room.slot)) / smallFile }

// Two and three low nodes, each with a stream of its own to trim, where the copies of checkpoints
// brought them, with the passes in every order, and with an install or a restart of
// B after the first round. Every file is counted. Whatever the order: no disk goes below its slot,
// no stream closes, and no pass hangs. All of them end, in every order, also after an install
// with its new sessions, and since task ll5 after a restart of B between two low nodes as well.
//
// One test for each kind of middle, twelve worlds each: the 36 worlds in one test took 709 s
// with the race detector on a loaded machine. Together they ask what the one test asked.
func TestReviewLowNodesInEveryOrder(t *testing.T) { lowNodesInEveryOrder(t, "") }

func TestReviewLowNodesInEveryOrderWithAnInstall(t *testing.T) { lowNodesInEveryOrder(t, "install") }

func TestReviewLowNodesInEveryOrderWithARestart(t *testing.T) { lowNodesInEveryOrder(t, "restart") }

func lowNodesInEveryOrder(t *testing.T, middle string) {
	orders := [][]int{{roleA, roleB, roleC}, {roleA, roleC, roleB}, {roleB, roleA, roleC}, {roleB, roleC, roleA}, {roleC, roleA, roleB}, {roleC, roleB, roleA}}
	for _, low := range [][]int{{roleB, roleC}, {roleA, roleB, roleC}} {
		{
			ended := map[string][]string{}
			for n, order := range orders {
				name := fmt.Sprintf("%d low, %s, order %v", len(low), middle, order)
				w := newTrimWorld(t, 8410+uint64(n))
				disks := map[int]*fullDisk{}
				for _, m := range low {
					disks[m] = w.fullDisk(m, 0)
					disks[m].free.Store(int64(disks[m].room.slot + uint64(copiedCheckpoint)*smallFile - 1))
					disks[m].lowest.Store(disks[m].free.Load())
				}
				w.write(roleA, 2) // B and C confirm it, each with a checkpoint that the other has no room for
				for range 40 {
					w.tick()
				}
				before := w.kind(kindOwn)
				trimmed := func(m int) bool { return w.trimmedAt(m) }
				round := func() {
					for _, m := range order {
						if !trimmed(m) {
							done := make(chan gcPass, 1)
							go func() { done <- w.passAt(m) }()
							select {
							case <-done:
							case <-time.After(gcWait):
								t.Fatalf("%s: a pass of node %d hangs", name, m)
							}
						}
					}
					w.tick()
				}
				round()
				switch middle {
				case "install":
					w.w.install()
					for range 5 {
						w.tick()
					}
					w.openAll() // an install ends the sessions
					for m := range w.svc {
						w.lookedAtAll(m)
					}
				case "restart":
					w.relaunch(true)
					setRoom(w.svc[roleB], disks[roleB].room)
					w.lookAfterRestart() // the first round ends as blocked and does not count
				}
				if middle == "restart" {
					trimmed = func(m int) bool { // B's stream of before is an earlier one now
						if m == roleB {
							return w.trimmed(before)
						}
						return w.trimmedAt(m)
					}
				}
				for n := 0; n < 150; n++ {
					all := true
					for _, m := range order {
						all = all && trimmed(m)
					}
					if all {
						break
					}
					if middle == "restart" {
						w.svc[roleB].trimAll(t.Context())
					}
					if middle == "restart" && !trimmed(roleB) {
						w.pass(before)
					}
					round()
				}
				var who []string
				for _, m := range []int{roleA, roleB, roleC} {
					if trimmed(m) {
						who = append(who, string(rune('A'+m)))
					}
				}
				key := strings.Join(who, "")
				ended[key] = append(ended[key], fmt.Sprint(order))
				for m, d := range disks {
					if d.lowest.Load() < int64(d.room.slot) {
						t.Errorf("%s: node %d had %d bytes free at the least, %d small files below its slot (%d intents, %d anchors)", name, m, d.lowest.Load(),
							(int64(d.room.slot)-d.lowest.Load()+smallFile-1)/smallFile, d.intents.Load(), d.marks.Load())
					}
					if w.svc[m].trimsStopped() {
						t.Errorf("%s: a stream of node %d is closed", name, m)
					}
				}
			}
			t.Logf("%d low nodes, %q in the middle: ended by order: %v", len(low), middle, ended)
			// Also after a restart of B between two low nodes, since task ll5
			// (TestReviewARestartBetweenTwoLowNodes). With three low nodes and a restart the journal
			// that B begins has ordinary frames that the other two have no room for: the text names
			// that as open. C ends in every order, as before; the others in some.
			if middle == "restart" && len(low) == 3 {
				for who, runs := range ended {
					if !strings.Contains(who, "C") {
						t.Errorf("3 low nodes, a restart: C does not end in %v", runs)
					}
				}
			} else if len(ended) != 1 || len(ended["ABC"]) != len(orders) {
				t.Errorf("%d low nodes, %q in the middle: not all end in every order: %v", len(low), middle, ended)
			}
		}
	}
}

// B has a release that waits and is restarted. Its first round of passes comes before the other
// nodes have told this lifetime how far they are, so each pass ends as blocked, before it gets
// to the release in its stream.
//
// Showed that the round counted as a look all the same: B held nothing for the release that
// waited, and below what is kept began a second one beside it.
//
// Closed by hb5 (R2 of REVIEW-8l5-1.md), and so turned round: a round counts only if no pass
// ended as blocked. The first round leaves B unknown, a later one finds the release that waits,
// and no second release is begun beside it.
func TestReviewShowsAFailedFirstRoundCountsAsALook(t *testing.T) {
	w := newTrimWorld(t, 8420)
	free, room := w.lowNode(roleB)
	cFree, cRoom := w.lowNode(roleC)
	cFree.Store(cRoom.slot) // C takes nothing, so B's releases wait
	before := w.kind(kindOwn)
	free.Store(room.slot + uint64(ownRelease)*smallFile)
	if p := w.pass(before); !errors.Is(p.err, retention.ErrNotDischarged) || p.trim.Release == (record.NormalRef{}) {
		t.Fatalf("%+v", p)
	}
	if h := w.svc[roleB].hold(); h.owed != 1 || !h.helps {
		t.Fatalf("%+v", h)
	}
	if p := w.pass(w.earlier); !errors.Is(p.err, ErrWriteFloor) {
		t.Fatalf("a second release before the restart: %+v", p)
	}
	w.relaunchAs(w.w.nodes[roleB].r.roles.cfg.Journal, true) // the same journal goes on
	if w.kind(kindOwn) != before {
		t.Fatal("another stream")
	}
	b := w.svc[roleB]
	setRoom(b, room)
	if h := b.hold(); !h.unknown {
		t.Fatalf("after the restart: %+v", h)
	}
	b.trimAll(t.Context()) // its first round
	for _, o := range b.RetentionObservation() {
		var why []string
		for _, r := range o.Blocked {
			why = append(why, r.Detail)
		}
		t.Logf("first round, journal %x: err %v, blocked %q", o.Stream.Journal[12:], o.Err, why)
	}
	h := b.hold()
	t.Logf("after the first round: %+v", h)
	if !h.unknown {
		t.Fatalf("a blocked first round counted as a look: %+v", h)
	}
	var p, again gcPass
	for n := 0; n < 100 && b.hold().unknown; n++ {
		w.tick()
		b.trimAll(t.Context())
	}
	for n := 0; n < 100; n++ {
		w.tick()
		if p = w.pass(w.earlier); p.err != nil {
			break
		}
	}
	for n := 0; n < 100; n++ {
		if again = w.pass(before); again.err != nil {
			break
		}
		w.tick()
	}
	t.Logf("the earlier stream: %v, release %v, reused %v; the stream of before: %v, reused %v; now held: %+v", p.err, p.trim.Release != (record.NormalRef{}), p.trim.Reused, again.err, again.trim.Reused, b.hold())
	if !errors.Is(again.err, retention.ErrNotDischarged) || !again.trim.Reused {
		t.Fatalf("the release of before no longer waits: err %v, blocked %d", again.err, len(again.blocked))
	}
	if h := b.hold(); h.unknown || h.owed == 0 {
		t.Errorf("after a look: %+v", h)
	}
	if errors.Is(p.err, retention.ErrNotDischarged) && p.trim.Release != (record.NormalRef{}) && !p.trim.Reused {
		t.Errorf("a second release beside the one that waits: %v", p.err)
	}
	if !errors.Is(p.err, ErrWriteFloor) {
		t.Errorf("the earlier stream: %v, want the write floor", p.err)
	}
}

// A release that waits, and then no pass on its stream ends with its unlinks: the stream is no
// longer a target. Its two files stayed held, as the text said. Showed what followed from it:
// below what is kept this node began no release of any other stream until it was restarted, and
// said "another release of this node waits" for one that no pass would ever look at again.
//
// Closed by task 8l5 (R3), and so turned round: a round over all streams forgets the release of
// a stream that is no target, and the trims of the others go on, below what is kept too.
func TestReviewAHeldReleaseThatNoPassEnds(t *testing.T) {
	w := newTrimWorld(t, 8430)
	b := w.svc[roleB]
	gone := w.kind(kindCopy)
	gone.Journal = id(250) // a stream that was a target once
	b.recordTrim(gone, gcPass{err: retention.ErrNotDischarged, trim: retention.TrimResult{Release: record.NormalRef{Sequence: 1}}})
	b.recordTrim(gone, gcPass{}) // a pass that found nothing to trim
	free, room := w.lowNode(roleB)
	free.Store(room.kept())
	for range 3 {
		b.trimAll(t.Context()) // every stream that B has: none of them is the one
	}
	b.trimMu.Lock()
	_, held := b.releases[gone]
	b.trimMu.Unlock()
	if held {
		t.Errorf("the stream that is no target still holds: %+v", b.hold())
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

// With trims off, as today. C is at what it keeps when B begins a new stream, as every start of a
// daemon does. C refuses the first frame, rightly. Then C has room.
//
// Showed that C was not sent the stream again: it asks a creator to start again by sending the
// checkpoint of that stream twice, and of a stream that it never took a frame of it had none.
// That was of the write floor (hb5-floor, on main), not of 8l5.
//
// Closed by task ll5 (R1b), and so turned round: with room C opens the copy, writes the
// checkpoint that says "nothing yet" and asks with it, without a further frame of B.
func TestReviewANewStreamThatFoundNoRoomIsAskedForAgain(t *testing.T) {
	c := newCatchUpWorld(t, 8450)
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
	free.Store(1 << 40)
	for range 500 {
		c.tick()
	}
	c.mu.Lock()
	said := fmt.Sprintf("%q", c.reports[roleC])
	c.mu.Unlock()
	t.Logf("with room, 500 rounds later: C has B's to %d of 2; C said %s", at(roleC), said)
	if at(roleC) != 2 {
		t.Errorf("C has B's to %d of 2", at(roleC))
	}
	c.write(roleB, 1)
	c.until("all of B's stream at C with its next frame", func() bool { return at(roleC) >= 3 })
}

// B and C are low, each with a release that waits. B is restarted, so its journal is a new one,
// and the release for its stream of before is written anew, into that journal.
//
// Showed that B's trim then waited for C without an end, though C freed itself meanwhile and had
// room: C refused the first frames of B's new stream while it was low, and was not sent them
// again (above).
//
// Closed by task ll5 (R1b), and so turned round: C asks for B's new journal once it has room,
// and B's trim ends without a further frame of B, which a node below its floor is not granted.
func TestReviewARestartBetweenTwoLowNodes(t *testing.T) {
	w := newTrimWorld(t, 8440)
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
	for n := 0; n < 300 && !w.trimmed(before); n++ {
		if !w.trimmedAt(roleC) {
			w.passAt(roleC)
		}
		w.svc[roleB].trimAll(t.Context())
		p = w.pass(before)
		w.tick()
	}
	now := w.own(roleB).Stream()
	atC := w.svc[roleC].current().receiver.Status(now)
	var said string
	for _, o := range w.svc[roleB].RetentionObservation() {
		if o.Stream == before && o.Err != nil {
			said = fmt.Sprintf("%v, %d not discharged", o.Err, len(o.Undischarged))
		}
	}
	t.Logf("B's stream of before: trimmed %v (%v); C trimmed its own: %v, has %d small files above its slot, and B's new stream to %d of %d; B has %d above its slot and holds %+v; the operator reads: %s",
		w.trimmed(before), p.err, w.trimmedAt(roleC), disks[roleC].above(), atC.Through, w.own(roleB).Next()-1, disks[roleB].above(), w.svc[roleB].hold(), said)
	if !w.trimmedAt(roleC) {
		t.Fatal("C did not free itself")
	}
	if !w.trimmed(before) || atC.Through == 0 {
		t.Error("B's trim does not end without a further frame of B")
	}
	for m, d := range disks {
		if d.lowest.Load() < int64(d.room.slot) {
			t.Errorf("node %d went %d bytes below its slot", m, int64(d.room.slot)-d.lowest.Load())
		}
	}
}

// B is restarted while low with a copy of C's stream that lags, and takes A's checkpoint for it
// from its copy of A's stream (olderInCopy). What it takes is a frame of A's present lifetime in
// that copy, about C's stream and no other, and it ends within B's copy of C's stream; the trim
// goes no further than it.
func TestReviewWhatARestartedNodeReadsFromACopy(t *testing.T) {
	w := newTrimWorld(t, 8460)
	free, room := w.lowNode(roleB)
	w.write(roleA, 1)
	w.until("A's checkpoints at B", func() bool { return w.ahead(roleA, roleB) == 0 })
	free.Store(room.kept())
	w.write(roleC, 3)
	for range 20 {
		w.tick()
	}
	s, a := w.kind(kindCopy), w.w.nodes[roleA].launch
	// A sends its last checkpoints again on a new session (own_frames.go), and then B need not look into the copy. An A that was
	// started again, or an older one, does not.
	w.svc[roleA].journals.frames.drop(w.own(roleA).Stream(), math.MaxUint64)
	w.relaunch(true)
	b := w.svc[roleB]
	setRoom(b, room)
	w.lookedAtAll(roleB)
	end := b.current().receiver.Status(s).Through
	if end >= w.own(roleC).Next()-1 {
		t.Fatalf("B has all of C: %d", end)
	}
	// Two frames that A never wrote stand in B's copy of A's stream, behind all that A sent: a
	// checkpoint of A about C's stream that ends beyond B's copy of it, and one of another
	// lifetime of A that ends within it. Neither may be what B takes.
	refs := map[uint64]record.NormalRef{}
	if err := segment.ScanOriginSource(t.Context(), w.disks[roleC].Simulator, s, trimLimits, func(ref record.NormalRef, _ []byte) error {
		refs[ref.Sequence] = ref
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	ofA := w.own(roleA).Stream()
	next := b.current().receiver.Status(ofA).Through + 1
	planted := map[string]receiver.Action{}
	rep, err := b.current().receiver.Ingest(t.Context(), a.Node, lookCheckpoint(t, ofA, next, a, s, refs[end+1]))
	if err != nil {
		t.Fatal(err)
	}
	planted["beyond the copy"] = rep.Action
	other := a
	other.Incarnation = id(98)
	if rep, err = b.current().receiver.Ingest(t.Context(), a.Node, lookCheckpoint(t, ofA, next+1, other, s, refs[end])); err == nil {
		planted["of another lifetime"] = rep.Action
	}
	t.Logf("planted in B's copy of A's stream: %v (%v); the copy of C's stream ends at %d", planted, err, end)
	if planted["beyond the copy"] != receiver.Appended {
		t.Fatalf("the frame beyond the copy was not taken: %v", planted)
	}
	inCopy := map[record.NormalRef]bool{}
	src, err := b.current().receiver.Copy(w.own(roleA).Stream())
	if err != nil {
		t.Fatal(err)
	}
	cur, err := src.Cursor(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for {
		_, ref, err := cur.Next(t.Context())
		if err != nil {
			break
		}
		inCopy[ref] = true
	}
	trims := b.current().trims
	real, taken := trims.found, 0
	trims.found = func(l record.Launch, of record.OriginStream, c olderCheckpoint) {
		taken++
		r, err := record.DecodeNormal(c.frame)
		if err != nil {
			t.Fatal(err)
		}
		ref, err := record.NormalReference(c.frame)
		if err != nil {
			t.Fatal(err)
		}
		f := r.Payload.(record.NormalFrontier)
		if l != a || of != s || r.Creator != a || f.Stream != s || f.Durable != c.durable || c.durable > end || c.durable == 0 || !inCopy[ref] {
			t.Errorf("read from the copy: of A %v, about C's stream %v, to %d with an end of %d, a frame of the copy %v", r.Creator == a, f.Stream == s, c.durable, end, inCopy[ref])
		}
		real(l, of, c)
	}
	for n := 0; n < 100 && !w.trimmed(s); n++ {
		w.pass(s)
		w.tick()
	}
	if _, _, lowest := w.layout(s); taken == 0 || !w.trimmed(s) || lowest > end+1 {
		t.Errorf("%d checkpoints read from the copy, trimmed %v, to %d with a copy that ends at %d", taken, w.trimmed(s), lowest, end)
	}
}
