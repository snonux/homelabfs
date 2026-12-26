package normalnode

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/retention"
)

// hb5 R2 (REVIEW-8l5-1.md): a round counts as a look only if no pass ended as blocked.
// A pass that ends as blocked has not read the releases in its stream.

// A pass that ended as blocked, or with an error before it read the stream, has not looked.
// A waiting release, a write-floor refusal from Trim, and a finished trim have.
// Even a known pin can stop a pass before it reads the journal.
func TestAPassLooksOnlyWhenItReadItsStream(t *testing.T) {
	for _, c := range []struct {
		name string
		p    gcPass
		want bool
	}{
		{"unknown floors", gcPass{blocked: []retention.Reason{{Unknown: true, Detail: "UNKNOWN: no durable receiver checkpoint"}}}, false},
		{"error before the stream", gcPass{err: errRetentionNoAuthority}, false},
		{"waiting release", gcPass{err: retention.ErrNotDischarged, trim: retention.TrimResult{Release: record.NormalRef{Sequence: 1}}}, true},
		{"write floor after the look", gcPass{err: ErrWriteFloor}, true},
		{"unlinks done", gcPass{trim: retention.TrimResult{Through: 8}}, true},
		{"nothing to trim, floors known", gcPass{blocked: []retention.Reason{{Detail: "pinned"}}}, false},
		{"nothing to trim, no reason", gcPass{}, false},
	} {
		if got := c.p.lookedAtStream(); got != c.want {
			t.Errorf("%s: looked %v, want %v (%+v)", c.name, got, c.want, c.p)
		}
	}
	unknown := gcPass{blocked: []retention.Reason{{Unknown: true, Detail: "UNKNOWN: no durable receiver checkpoint"}}}
	if !unknown.blockedUnknown() || unknown.lookedAtStream() {
		t.Error("a blocked pass needs an independent release check, even for a copy")
	}
}

func TestBlockedCopyNeedsProofOfNoRelease(t *testing.T) {
	w := newTrimWorld(t, 8662)
	own := w.own(roleB)
	unseen := map[record.OriginStream]bool{w.kind(kindCopy): true}
	if own.hasUnseenRelease(t.Context(), unseen) {
		t.Fatal("a copy with no release frame kept the round from counting")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if !own.hasUnseenRelease(ctx, unseen) {
		t.Fatal("a canceled scan proved the absence of a release")
	}
}

func blockedUnknown(why []retention.Reason) bool {
	for _, r := range why {
		if r.Unknown {
			return true
		}
	}
	return false
}

// After a start the others have not yet told this lifetime how far they are, so each pass of
// the first round ends as blocked. That round must not count: the node stays unknown, holds
// nothing below what is kept, and begins no second release beside one that waits.
func TestAFailedFirstRoundDoesNotCountAsALook(t *testing.T) {
	w := newTrimWorld(t, 8610)
	free, room := w.lowNode(roleB)
	cFree, cRoom := w.lowNode(roleC)
	cFree.Store(cRoom.slot) // C takes nothing, so B's releases wait
	before := w.kind(kindOwn)
	free.Store(room.slot + uint64(ownRelease)*smallFile)
	if p := w.pass(before); !errors.Is(p.err, retention.ErrNotDischarged) || p.trim.Release == (record.NormalRef{}) {
		t.Fatalf("%+v", p)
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
	b.trimAll(t.Context())
	blocked := 0
	for _, o := range b.RetentionObservation() {
		if blockedUnknown(o.Blocked) {
			blocked++
		}
	}
	if blocked == 0 {
		t.Fatal("the first round was not blocked")
	}
	if h := b.hold(); !h.unknown {
		t.Fatalf("a blocked first round counted as a look: %+v", h)
	}
	free.Store(room.slot + uint64(ownRelease)*smallFile)
	if p := w.pass(w.earlier); p.trim.Release != (record.NormalRef{}) && !p.trim.Reused {
		t.Fatalf("a second release after a blocked round: %+v", p)
	}
	var found gcPass
	for n := 0; n < 40; n++ {
		w.tick()
		b.trimAll(t.Context())
		found = w.pass(before)
		if !b.hold().unknown {
			break
		}
	}
	h := b.hold()
	if h.unknown {
		t.Fatalf("no later round looked: %+v, last pass %v", h, found.err)
	}
	if h.owed == 0 {
		t.Fatalf("the release of before was not found: %+v, last pass %v reused %v", h, found.err, found.trim.Reused)
	}
	free.Store(room.slot + uint64(ownRelease)*smallFile)
	if p := w.pass(w.earlier); !errors.Is(p.err, ErrWriteFloor) {
		t.Fatalf("a second release after the look: %+v held %+v", p, b.hold())
	}
}

// A round whose passes all read their streams counts, and the releases that wait are held.
func TestARoundCountsWhenNoPassEndedBlocked(t *testing.T) {
	w := newTrimWorld(t, 8620)
	b := w.svc[roleB]
	b.trimMu.Lock()
	b.lookedAtAll = false
	b.releases = map[record.OriginStream]releaseState{}
	b.trimMu.Unlock()
	if h := b.hold(); !h.unknown {
		t.Fatalf("before the round: %+v", h)
	}
	b.trimAll(t.Context())
	for _, o := range b.RetentionObservation() {
		if blockedUnknown(o.Blocked) {
			t.Fatalf("a pass ended as blocked: %+v", o)
		}
	}
	h := b.hold()
	if h.unknown || h.owed == 0 {
		t.Fatalf("a round that looked: %+v", h)
	}
}

// One pass of an own stream that ends as blocked is enough: the round does not count, and the
// node stays unknown. A blocked copy needs an independent check for a release.
func TestARoundWithOneBlockedPassDoesNotCount(t *testing.T) {
	w := newTrimWorld(t, 8630)
	free, room := w.lowNode(roleB)
	cFree, cRoom := w.lowNode(roleC)
	cFree.Store(cRoom.slot)
	before := w.kind(kindOwn)
	free.Store(room.slot + uint64(ownRelease)*smallFile)
	if p := w.pass(before); !errors.Is(p.err, retention.ErrNotDischarged) {
		t.Fatalf("%+v", p)
	}
	w.relaunchAs(w.w.nodes[roleB].r.roles.cfg.Journal, true)
	b := w.svc[roleB]
	setRoom(b, room)
	b.trimAll(t.Context())
	blocked := false
	for _, o := range b.RetentionObservation() {
		if o.Stream.Origin == b.self.Node && blockedUnknown(o.Blocked) {
			blocked = true
		}
	}
	if !blocked {
		t.Fatal("no own stream ended as blocked")
	}
	if h := b.hold(); !h.unknown {
		t.Fatalf("one blocked pass counted the round: %+v", h)
	}
}

// Once a round has looked, a later round whose passes end as blocked does not make the node
// unknown again: what it already found stays held.
func TestALaterBlockedRoundDoesNotForgetALook(t *testing.T) {
	w := newTrimWorld(t, 8645)
	b := w.svc[roleB]
	b.trimMu.Lock()
	b.lookedAtAll = false
	b.releases = map[record.OriginStream]releaseState{}
	b.trimMu.Unlock()
	b.trimAll(t.Context())
	before := b.hold()
	if before.unknown || before.owed == 0 {
		t.Fatalf("the first look: %+v", before)
	}
	round := b.current()
	round.trims.checkpoints = func(record.Launch, record.OriginStream) []byte { return nil }
	b.trimAll(t.Context())
	if h := b.hold(); h.unknown || h.owed == 0 {
		t.Fatalf("a later blocked round: %+v, after %+v", h, before)
	}
}
