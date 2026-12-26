package normalnode

// Independent review of hb5-round-accounting 5d8b1007 (R2 of REVIEW-8l5-1.md).
// A copy of another node's stream holds this node's waiting release: the
// release frame stands in the own journal, and only a pass of that copy finds
// it. Trim stays off in the daemon; these tests set CatchUpOptions.Retention.

import (
	"errors"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/retention"
)

func hideReplicaCheckpoint(b *CatchUp, replica record.Launch, stream record.OriginStream) {
	real := b.current().trims.checkpoints
	b.current().trims.checkpoints = func(l record.Launch, s record.OriginStream) []byte {
		if s == stream && l.Node == replica.Node {
			return nil
		}
		return real(l, s)
	}
}

func ownPassesLooked(b *CatchUp) bool {
	n := 0
	for _, o := range b.RetentionObservation() {
		if o.Stream.Origin != b.self.Node {
			continue
		}
		n++
		if blockedUnknown(o.Blocked) {
			return false
		}
	}
	return n > 0
}

func copyPassBlockedUnknown(b *CatchUp, copy record.OriginStream) bool {
	for _, o := range b.RetentionObservation() {
		if o.Stream == copy {
			return o.Err == nil && blockedUnknown(o.Blocked)
		}
	}
	return false
}

func releaseFrames(t *testing.T, w *trimWorld, s record.OriginStream) int {
	t.Helper()
	n := 0
	err := segment.ScanOriginSource(t.Context(), w.disks[roleB].Simulator, s, trimLimits, func(ref record.NormalRef, _ []byte) error {
		if ref.Kind == record.NormalSourceReleaseKind {
			n++
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func restartWithWaitingCopyRelease(t *testing.T, seed uint64) (*trimWorld, *CatchUp, record.OriginStream, *diskRoom, *atomic.Uint64) {
	t.Helper()
	w := newTrimWorld(t, seed)
	free, room := w.lowNode(roleB)
	cFree, cRoom := w.lowNode(roleC)
	cFree.Store(cRoom.slot)
	copyOfC := w.kind(kindCopy)
	free.Store(room.slot + uint64(ownRelease)*smallFile)
	if p := w.pass(copyOfC); !errors.Is(p.err, retention.ErrNotDischarged) || p.trim.Release == (record.NormalRef{}) {
		t.Fatalf("copy release: %+v", p)
	}
	if h := w.svc[roleB].hold(); h.owed != 1 || !h.helps {
		t.Fatalf("before the restart: %+v", h)
	}
	w.relaunchAs(w.w.nodes[roleB].r.roles.cfg.Journal, true)
	b := w.svc[roleB]
	setRoom(b, room)
	hideReplicaCheckpoint(b, w.w.nodes[roleA].launch, copyOfC)
	return w, b, copyOfC, room, free
}

func awaitCopyBlockedOwnLooked(t *testing.T, w *trimWorld, b *CatchUp, copy record.OriginStream) {
	t.Helper()
	for n := 0; n < 40; n++ {
		w.tick()
		b.trimAll(t.Context())
		if ownPassesLooked(b) && copyPassBlockedUnknown(b, copy) {
			return
		}
	}
	t.Fatalf("no window: own looked %v, copy blocked %v, hold %+v", ownPassesLooked(b), copyPassBlockedUnknown(b, copy), b.hold())
}

// A waiting release of a copy, a restart that keeps the journal, and a copy
// whose pass stays blocked because one replica has not told this lifetime of
// that stream. Own streams can look. The round must not count, and no second
// release may begin below what is kept.
func TestReviewCopyReleaseMissedWhileCopyBlocked(t *testing.T) {
	w, b, copyOfC, room, free := restartWithWaitingCopyRelease(t, 8720)
	before := releaseFrames(t, w, w.kind(kindOwn))
	awaitCopyBlockedOwnLooked(t, w, b, copyOfC)
	h := b.hold()
	t.Logf("window: hold %+v own looked %v copy blocked %v", h, ownPassesLooked(b), copyPassBlockedUnknown(b, copyOfC))
	if !h.unknown && h.owed == 0 {
		t.Errorf("the round counted and the waiting release of the copy was not held: %+v", h)
	}
	free.Store(room.slot + uint64(ownRelease)*smallFile)
	p := w.pass(w.earlier)
	if p.trim.Release != (record.NormalRef{}) && !p.trim.Reused {
		t.Errorf("a second release began beside the copy's waiting release: err %v reused %v hold %+v", p.err, p.trim.Reused, b.hold())
	}
	if got := releaseFrames(t, w, w.kind(kindOwn)); got > before {
		t.Errorf("release frames in the own journal: %d, before the restart %d", got, before)
	}
}

// Once the hidden checkpoint is back, a later pass of the copy finds the
// waiting release. A miss of the look is not a lost frame.
func TestReviewCopyReleaseFoundOnceTheCopyLooks(t *testing.T) {
	w, b, copyOfC, _, _ := restartWithWaitingCopyRelease(t, 8721)
	awaitCopyBlockedOwnLooked(t, w, b, copyOfC)
	b.current().trims.checkpoints = b.transport.table.checkpoint
	var found gcPass
	for n := 0; n < 40; n++ {
		w.tick()
		b.trimAll(t.Context())
		found = w.pass(copyOfC)
		if errors.Is(found.err, retention.ErrNotDischarged) && found.trim.Reused {
			break
		}
	}
	if !errors.Is(found.err, retention.ErrNotDischarged) || !found.trim.Reused {
		t.Fatalf("the copy never found the waiting release: err %v reused %v blocked %v", found.err, found.trim.Reused, found.blocked)
	}
	if h := b.hold(); h.owed == 0 {
		t.Fatalf("the found release is not held: %+v", h)
	}
}

// A new own stream that already holds a release frame: a blocked pass of that
// stream keeps the round from counting.
func TestReviewNewOwnStreamWithReleaseDoesNotCount(t *testing.T) {
	w := newTrimWorld(t, 8722)
	free, room := w.lowNode(roleB)
	cFree, cRoom := w.lowNode(roleC)
	cFree.Store(cRoom.slot)
	copyOfC := w.kind(kindCopy)
	w.relaunch(true)
	b := w.svc[roleB]
	setRoom(b, room)
	w.lookedAtAll(roleB)
	wrote := false
	for n := 0; n < 40; n++ {
		w.tick()
		free.Store(room.slot + uint64(ownRelease)*smallFile)
		p := w.pass(copyOfC)
		if errors.Is(p.err, retention.ErrNotDischarged) && p.trim.Release != (record.NormalRef{}) {
			wrote = true
			break
		}
	}
	if !wrote || !b.current().own.hasUnseenRelease(t.Context(), map[record.OriginStream]bool{copyOfC: true}) {
		t.Fatal("the new journal has no release frame")
	}
	b.trimMu.Lock()
	b.lookedAtAll = false
	b.releases = map[record.OriginStream]releaseState{}
	b.trimMu.Unlock()
	b.current().trims.checkpoints = func(record.Launch, record.OriginStream) []byte { return nil }
	b.trimAll(t.Context())
	if h := b.hold(); !h.unknown {
		t.Fatalf("a new own stream that holds a release counted while blocked: %+v", h)
	}
}

// With retention unset the default path holds nothing and counts no look.
func TestReviewRoundAccountingLeavesTrimsOff(t *testing.T) {
	c := newCatchUpWorld(t, 8723)
	c.openAll()
	c.write(roleB, 2)
	c.until("the frames", func() bool { return c.through(roleB, roleA) >= 2 && c.through(roleB, roleC) >= 2 })
	for m, svc := range c.svc {
		if svc.current().trims != nil || svc.hold() != (trimHold{}) {
			t.Fatalf("node %d: trims %v hold %+v", m, svc.current().trims != nil, svc.hold())
		}
		svc.trimMu.Lock()
		on, all := svc.trimsOn, svc.lookedAtAll
		svc.trimMu.Unlock()
		if on || all {
			t.Fatalf("node %d: trimsOn %v lookedAtAll %v", m, on, all)
		}
	}
}
