package normalnode

// Attacks of the second look at the late copies of a stopped node (docs/reviews/REVIEW-ad5-late.md, "Second look").

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// reviewAd5Behind is a full B that has frames up to has, and all frames of A by their place.
func reviewAd5Behind(t *testing.T, seed uint64) (c *catchUpWorld, b *CatchUp, stream record.OriginStream, frames map[uint64][]byte, has uint64) {
	t.Helper()
	c, stream = reviewAd5Late(t, seed, 4)
	src, _, err := receiver.LookAtCopy(t.Context(), c.disks[roleC], stream, catchUpLimits)
	if err != nil {
		t.Fatal(err)
	}
	frames = map[uint64][]byte{}
	if _, err := src.EachBack(t.Context(), func(raw []byte, ref record.NormalRef) (bool, error) {
		frames[ref.Sequence] = append([]byte(nil), raw...)
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	b = c.service(roleB)
	return c, b, stream, frames, b.copyThrough(stream)
}

// What a full count does to each kind of frame, and to the copy behind S2.
func TestReviewAd5FullCountBesideS2(t *testing.T) {
	c, b, stream, frames, has := reviewAd5Behind(t, 9911)
	a := c.w.nodes[roleA].launch.Node
	sent := func(n uint64, want receiver.Action) {
		t.Helper()
		if out, err := b.ingestSent(t.Context(), a, frames[n]); err != nil || out.Action != want {
			t.Errorf("frame %d: action %d, want %d (%v)", n, out.Action, want, err)
		}
	}
	sent(has, receiver.Duplicate)
	sent(has+1, receiver.Blocked)
	sent(has+3, receiver.Blocked)
	took := b.lateCopies.took
	for n := has + 1; n <= has+2; n++ {
		if out, err := b.ingest(t.Context(), c.w.nodes[roleC].launch.Node, frames[n]); err != nil || out.Action != receiver.Appended {
			t.Fatalf("S2, frame %d: %d %v", n, out.Action, err)
		}
	}
	sent(has+2, receiver.Duplicate)
	sent(has+3, receiver.Blocked)
	if b.lateCopies.took != took || b.roomAgain(t.Context(), b.current(), stream) {
		t.Errorf("S2 was counted, or A is asked again: %d, was %d", b.lateCopies.took, took)
	}
}

// A frame that the receiver refuses before it looks at the disk leaves nothing there, so it must not use up the room.
func TestReviewAd5ARejectedFrameTakesNoRoom(t *testing.T) {
	c, b, _, frames, has := reviewAd5Behind(t, 9912)
	l := &b.lateCopies
	l.mu.Lock()
	l.full, l.most = false, 1<<30
	l.mu.Unlock()
	took := l.took
	for range 5 {
		if _, err := b.ingestSent(t.Context(), record.UUID{9}, frames[has+1]); !errors.Is(err, receiver.ErrRejected) {
			t.Fatal(err)
		}
	}
	if l.took != took {
		t.Errorf("five rejected frames took %d bytes of the room", l.took-took)
	}
	took = l.took
	if out, err := b.ingestSent(t.Context(), c.w.nodes[roleA].launch.Node, frames[has+3]); err != nil || out.Action != receiver.Hole || l.took != took {
		t.Errorf("a hole: %d %v, took %d", out.Action, err, l.took-took)
	}
}
