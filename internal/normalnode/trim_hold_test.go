package normalnode

import (
	"errors"
	"fmt"
	"regexp"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/retention"
)

// Task 8l5: what the releases of a node that wait hold of its room (trim_hold.go), after L2 and L3
// of REVIEW-hb5-trim-look.md. Unlike the tests of that review, the disks here lose the room of
// each small file that is really written, and get it back with each frame that is unlinked.

var frameFile = regexp.MustCompile(`^rename .*/s[0-9]+\.hfsn$`)

// countedDisk is lowNode for a disk that counts: each frame that m publishes, its own or a copy,
// takes one small file from free, and each unlink of one gives it back. lowest is the least that
// was ever free after the test set it.
type countedDisk struct {
	free, lowest atomic.Uint64
	room         *diskRoom
}

func (c *catchUpWorld) countedDisk(m int) *countedDisk {
	d := &countedDisk{}
	var free *atomic.Uint64
	free, d.room = c.lowNode(m)
	d.free.Store(free.Load())
	d.lowest.Store(free.Load())
	step := func(op string) error {
		switch {
		case frameFile.MatchString(op):
			d.lowest.Store(min(d.lowest.Load(), d.free.Add(^uint64(smallFile-1))))
		case len(op) > 7 && op[:7] == "unlink " && frameFile.MatchString("rename " + op[7:]):
			d.free.Add(smallFile)
		}
		free.Store(d.free.Load())
		return nil
	}
	c.disks[m].step.Store(&step)
	c.w.t.Cleanup(func() { c.disks[m].step.Store(nil) })
	return d
}

// set gives the disk so many bytes, as the test's first word about it.
func (d *countedDisk) set(c *catchUpWorld, m int, free uint64) {
	d.free.Store(free)
	d.lowest.Store(free)
	// The answer is read from the atomic that lowNode made; one step of the disk copies it.
	if f := c.disks[m].step.Load(); f != nil {
		_ = (*f)("")
	}
}

// ahead is how many frames of from's own stream node m lacks.
func (w *trimWorld) ahead(from, m int) uint64 {
	return w.own(from).Next() - 1 - w.svc[m].current().receiver.Status(w.own(from).Stream()).Through
}

// passAt runs one pass of node m on its own stream and records it, as trimAll does.
func (w *trimWorld) passAt(m int) gcPass {
	s := w.own(m).Stream()
	p := w.svc[m].current().trims.passOn(w.w.t.Context(), gcTarget{stream: s})
	w.svc[m].recordTrim(s, p)
	return p
}

// trimmedAt is trimmed for node m's own stream.
func (w *trimWorld) trimmedAt(m int) bool {
	anchors, lowest := 0, uint64(0)
	names, err := journalFiles(w.w.t.Context(), w.disks[m].Simulator, segment.OriginDirectory(w.own(m).Stream()))
	if err != nil {
		w.w.t.Fatal(err)
	}
	for _, name := range names {
		var n uint64
		switch name[0] {
		case 'a':
			anchors++
		case 's':
			if _, err := fmt.Sscanf(name, "s%d.hfsn", &n); err == nil && (lowest == 0 || n < lowest) {
				lowest = n
			}
		}
	}
	return anchors > 0 && lowest > uint64(trimLimits.Instance.Segments)
}

// L2. B and C are low at once, where the copies of checkpoints brought them: just below the room
// of one more. Each has a stream of its own to trim and lacks checkpoints of the other, which
// stand in front of the other's release. Each release needs the other node's copy of it.
//
// Both must end, without more disk, and the room of the open slot is never touched.
func TestTwoLowNodesFreeEachOther(t *testing.T) {
	w := newTrimWorld(t, 8100)
	b, c := w.countedDisk(roleB), w.countedDisk(roleC)
	rest := b.room.slot + uint64(copiedCheckpoint)*smallFile - 1
	b.set(w.catchUpWorld, roleB, rest)
	c.set(w.catchUpWorld, roleC, rest)
	// A writes; B and C confirm it, each with a checkpoint that the other one has no room for.
	w.write(roleA, 2)
	for range 40 {
		w.tick()
	}
	if w.ahead(roleB, roleC) == 0 || w.ahead(roleC, roleB) == 0 {
		t.Fatalf("no checkpoint in front: C lacks %d of B, B lacks %d of C", w.ahead(roleB, roleC), w.ahead(roleC, roleB))
	}
	t.Logf("C lacks %d frames of B and B %d of C; free above the slot: B %d files, C %d", w.ahead(roleB, roleC), w.ahead(roleC, roleB),
		(b.free.Load()-b.room.slot)/smallFile, (c.free.Load()-c.room.slot)/smallFile)
	var pb, pc gcPass
	for n := 0; n < 200 && !(w.trimmedAt(roleB) && w.trimmedAt(roleC)); n++ {
		if !w.trimmedAt(roleB) {
			pb = w.passAt(roleB)
		}
		if !w.trimmedAt(roleC) {
			pc = w.passAt(roleC)
		}
		w.tick()
	}
	if !w.trimmedAt(roleB) || !w.trimmedAt(roleC) {
		t.Errorf("two low nodes wait for each other: B trimmed %v (%v), C trimmed %v (%v)", w.trimmedAt(roleB), pb.err, w.trimmedAt(roleC), pc.err)
	}
	for name, d := range map[string]*countedDisk{"B": b, "C": c} {
		if low := d.lowest.Load(); low < d.room.slot {
			t.Errorf("%s: %d bytes were free at the least, a slot needs %d", name, low, d.room.slot)
		}
	}
	if w.svc[roleB].trimsStopped() || w.svc[roleC].trimsStopped() {
		t.Error("a stream is closed")
	}
}

// L3. B is low and has a trim due on each kind of stream. A release that waits holds the room of
// its intent and its anchor, so the next one must not be begun with that room.
//
// With the room of five small files above the slot, the releases that wait at one time, each with
// its intent and anchor, never need more than those five; and each trim ends in its turn.
func TestReleasesThatWaitAreCounted(t *testing.T) {
	w := newTrimWorld(t, 8110)
	b := w.countedDisk(roleB)
	const above = 5
	b.set(w.catchUpWorld, roleB, b.room.slot+above*smallFile)
	wait := map[record.OriginStream]bool{}
	for range 3 {
		for kind := range trimKinds {
			s := w.kind(kind)
			if w.trimmed(s) {
				continue
			}
			p := w.pass(s)
			wait[s] = errors.Is(p.err, retention.ErrNotDischarged) && p.trim.Release != (record.NormalRef{})
			due, wrote := 0, (b.room.slot+above*smallFile-b.free.Load())/smallFile
			for _, waits := range wait {
				if waits {
					due += int(ownRelease) - 1 // its intent and its anchor
				}
			}
			if int(wrote)+due > above {
				t.Fatalf("kind %d: %d small files are written and %d more are due, with room for %d", kind, wrote, due, above)
			}
		}
	}
	b.set(w.catchUpWorld, roleB, b.room.slot+above*smallFile) // what the frames took is not the point from here on
	for kind := range trimKinds {
		w.finish(w.kind(kind))
	}
	if w.svc[roleB].trimsStopped() {
		t.Error("B's stream is closed")
	}
}

// B is low, lacks the last frames of C, and is restarted with a power loss, still low. A has
// confirmed more of C's stream than B holds, and what B knew of A's older checkpoints was in
// memory.
//
// B must trim its copy all the same, without more disk: A's older checkpoint is a frame in B's
// copy of A's stream.
func TestALowNodeTrimsItsCopyAfterARestart(t *testing.T) {
	w := newTrimWorld(t, 8120)
	free, room := w.lowNode(roleB)
	free.Store(room.kept())
	w.write(roleC, 3)
	for range 20 {
		w.tick()
	}
	s, a := w.kind(kindCopy), w.w.nodes[roleA].launch
	end := w.svc[roleB].current().receiver.Status(s).Through
	if end >= w.own(roleC).Next()-1 || w.svc[roleB].transport.table.within(a, s, end) == nil {
		t.Fatalf("B has C's to %d", end)
	}
	w.relaunch(true)
	w.svc[roleB].roles.room = room
	var p gcPass
	for n := 0; n < 100 && !w.trimmed(s); n++ {
		p = w.pass(s)
		w.tick()
	}
	now := w.svc[roleB].current().receiver.Status(s).Through
	if now != end {
		t.Fatalf("B's copy went from %d to %d: it had room", end, now)
	}
	if !w.trimmed(s) {
		t.Errorf("a node restarted while low does not trim its copy: err %v, blocked %v", p.err, p.blocked)
	}
}
