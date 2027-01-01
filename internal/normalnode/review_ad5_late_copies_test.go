package normalnode

// Attacks of the independent review of "Bound the late copies of a stopped node" (docs/reviews/REVIEW-ad5-late.md).

import (
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// reviewAd5Late is B stopped with room for few frames of A, and behind C, which has all of them.
func reviewAd5Late(t *testing.T, seed uint64, few int64) (c *catchUpWorld, stream record.OriginStream) {
	t.Helper()
	c = newCatchUpWorld(t, seed)
	c.openAll()
	c.write(roleA, 3)
	c.until("the frames of before", func() bool { return c.through(roleA, roleB) >= 3 && c.through(roleA, roleC) >= 3 })
	b := c.service(roleB)
	stream = c.own(roleA).Stream()
	store := c.stoppedStore(roleB)
	b.mu.Lock()
	b.takeover = &takeoverStart{answers: store}
	b.lateCopies.most = few * record.WorkOf(ownFrameOf(t, stream, 4, c.w.nodes[roleA].launch))
	b.mu.Unlock()
	c.write(roleA, 12)
	c.until("C has all, and B refuses", func() bool { return c.through(roleA, roleC) >= 15 && c.reported(roleB, "late frames refused") })
	return c, stream
}

// S2 brings a node that lives on what the other one of the pair has and it has not: that was counted at D1 and D5, and can be all of A's journal.
func TestReviewAd5S2BringsMoreThanTheLateFrames(t *testing.T) {
	c, stream := reviewAd5Late(t, 9901, 4)
	p := attemptOver(t, c.w.authority)
	r := c.reporterAt(roleB, p)
	r.takesCopiesOf(c.service(roleB))
	if _, still := c.service(roleB).still(); still {
		t.Fatal("this node has no round, so it is not the case")
	}
	src, _, err := receiver.LookAtCopy(t.Context(), c.disks[roleC], stream, catchUpLimits)
	if err != nil {
		t.Fatal(err)
	}
	had, _, err := receiver.LookAtCopy(t.Context(), c.disks[roleB], stream, catchUpLimits)
	if err != nil {
		t.Fatal(err)
	}
	var lacks [][]byte
	if _, err := src.EachBack(t.Context(), func(raw []byte, ref record.NormalRef) (bool, error) {
		if ref.Sequence >= had.Next() {
			lacks = append([][]byte{raw}, lacks...)
		}
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	t.Logf("B has %d frames, C %d", had.Next()-1, src.Next()-1)
	for range 3 {
		err = r.storeFrames(t.Context(), stream, lacks)
	}
	if err != nil {
		t.Errorf("S2 at a node that lives: %v", err)
	}
	if ok, err := receiver.HasCopy(t.Context(), c.disks[roleB], refAt(t, src, src.Next()-1)); err != nil || !ok {
		t.Errorf("B has not the last frame: %v", err)
	}
	c.service(roleB).lateCopies.mu.Lock()
	c.service(roleB).lateCopies.most = 1 << 30
	c.service(roleB).lateCopies.mu.Unlock()
	if err := r.storeFrames(t.Context(), stream, lacks); err != nil { // so nothing but the new limit held it
		t.Errorf("S2 without the limit: %v", err)
	}
}

func refAt(t *testing.T, src *segment.OriginSource, n uint64) (out record.NormalRef) {
	t.Helper()
	if _, err := src.EachBackIn(t.Context(), n, n, func(_ []byte, ref record.NormalRef) (bool, error) { out = ref; return false, nil }); err != nil {
		t.Fatal(err)
	}
	return out
}

// A refusal that stays must not ask A to send the same again at each step, as the one of a full pin does not (roomAgain).
func TestReviewAd5ARefusedFrameIsNotAskedForAgain(t *testing.T) {
	c, _ := reviewAd5Late(t, 9902, 4)
	refused := func() (n int) {
		c.mu.Lock()
		defer c.mu.Unlock()
		for _, r := range c.reports[roleB] {
			if strings.HasPrefix(r, "copy: ") && strings.Contains(r, "not taken") {
				n++
			}
		}
		return n
	}
	before := refused()
	for range 300 {
		c.tick()
	}
	if n := refused() - before; n > 2 {
		t.Errorf("in 300 steps A sent the refused frames again %d times", n)
	}
}
