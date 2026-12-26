package normalnode

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/retention"
)

// A new backup pin can make a previously releasable copy untrimmable,
// even with all of its floors known. The release still needs room.
type withBackupPin struct {
	*trimWorld
	copy record.OriginStream
}

func (w withBackupPin) Acquire(ctx context.Context, volume record.UUID) (RetentionLease, error) {
	l, err := w.trimWorld.Acquire(ctx, volume)
	if err != nil {
		return nil, err
	}
	ev := l.Evidence()
	ev.Pins = append(ev.Pins, retention.Pin{Category: retention.CategoryBackup, Stream: w.copy, From: 1, ID: "backup"})
	return trimLease{ev}, nil
}

func TestConfirmPinnedCopyStillOwesItsEarlierRelease(t *testing.T) {
	w := newTrimWorld(t, 8847)
	free, room := w.lowNode(roleB)
	cFree, cRoom := w.lowNode(roleC)
	cFree.Store(cRoom.slot)
	copyOfC := w.kind(kindCopy)
	free.Store(room.slot + uint64(ownRelease)*smallFile)
	if p := w.pass(copyOfC); !errors.Is(p.err, retention.ErrNotDischarged) || p.trim.Release == (record.NormalRef{}) {
		t.Fatalf("first release: %+v", p)
	}
	w.relaunchAs(w.w.nodes[roleB].r.roles.cfg.Journal, false)
	b := w.svc[roleB]
	setRoom(b, room)
	b.current().trims.o.Leases = withBackupPin{w, copyOfC}
	before := releaseFrames(t, w, w.kind(kindOwn))
	for range 40 {
		w.tick()
		b.trimAll(t.Context())
		if ownPassesLooked(b) && !copyPassBlockedUnknown(b, copyOfC) {
			break
		}
	}
	if !ownPassesLooked(b) || copyPassBlockedUnknown(b, copyOfC) {
		t.Fatal("the floors never became known")
	}
	if p := w.pass(copyOfC); p.err != nil || p.trim.Release != (record.NormalRef{}) {
		t.Fatalf("expected a pinned copy with no release check: %+v", p)
	}
	if h := b.hold(); !h.unknown && h.owed == 0 {
		t.Errorf("known backup pin hid the waiting release: %+v", h)
	}
	free.Store(room.slot + uint64(ownRelease)*smallFile)
	if p := w.pass(w.earlier); p.trim.Release != (record.NormalRef{}) && !p.trim.Reused {
		t.Errorf("second release started: %v", p.err)
	}
	if after := releaseFrames(t, w, w.kind(kindOwn)); after > before {
		t.Errorf("own release frames: before %d, after %d", before, after)
	}
}
