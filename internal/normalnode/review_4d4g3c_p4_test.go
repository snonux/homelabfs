package normalnode

import (
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/replication/origin"
)

// Review of r15-one-order-4d4g3c-p4 (649a1120), my own attacks: P5 with the other launches
// of B's node, and A's wait for its partner (PartnerWait). Report: REVIEW-r15-4d4g-3.md,
// part 2j. A test that shows a finding logs it and says "cured" once it no longer occurs.

// Another launch of B's node, with its disk and as if it had lost it. An own write is
// answered and released, then A and B lose their power. The new launch of B's node:
//
//   - without an authority pins nothing (and runs no trim);
//   - under the old authority, which names the launch before, keeps the whole copy of A's
//     stream, however often it is asked and however the copy grows;
//   - under the successor keeps the whole copy of the old stream.
//
// A launch that found the copy empty at its first look (a lost disk) is asked again once
// the copy has frames: what it says is logged (N1).
func TestLook3cP5TheOtherLaunchesOfBsNode(t *testing.T) {
	for _, lostDisk := range []bool{false, true} {
		w := newReleasedWorld(t, 242)
		first := w.authority
		write := w.asks("own")
		if s := write.status(); !effect(s) {
			t.Fatalf("the own write: %+v", s)
		}
		if held, receipts := w.release(); held != 0 || receipts != 1 {
			t.Fatalf("B holds %d slots and has %d receipts", held, receipts)
		}
		oldA, oldB := w.nodes[roleA], w.nodes[roleB].launch
		stream := originStream(first, oldA.launch.Node, oldA.r.roles.cfg.Journal)
		w.cut(true)
		b := w.nodes[roleB].r
		if b.local == oldB || b.local.Node != oldB.Node {
			t.Fatalf("B's node is launch %v after %v", b.local, oldB)
		}
		if _, why, held := lookPins(t, b, stream, 100); held {
			t.Fatalf("a launch without an authority pins: %s", why)
		}
		if err := b.Install(first); err != nil {
			t.Fatalf("the old authority on another launch of B's node: %v", err)
		}
		if !b.pinsCopy(stream) || b.roles.partners.of(b.hash) != nil {
			t.Fatalf("the other launch looks at the pin of A's stream: %v; it has roles of B: %v", b.pinsCopy(stream), b.roles.partners.of(b.hash) != nil)
		}
		ends := []uint64{100, 100, 250, 90}
		if lostDisk {
			ends = []uint64{0, 0, 250, 90}
		}
		for i, last := range ends {
			from, why, held := lookPins(t, b, stream, last)
			switch {
			case lostDisk && !held:
				if i == 2 {
					t.Log("N1: a launch of B's node that found its copy of A's stream empty at its first look pins nothing of what it copies later; the frames of slots that the launch before released are among them")
				}
			case lostDisk && i >= 2:
				t.Logf("N1 is cured: with a copy that ends at %d the launch pins from %d (%s)", last, from, why)
			case !held || from != 0 || !strings.Contains(why, "does not know what was released") || !strings.Contains(why, "covers frame 100"):
				t.Fatalf("look %d, the copy ends at %d: the other launch pins %v from %d (%s)", i, last, held, from, why)
			}
		}
		for _, role := range []int{roleA, roleC} {
			if _, why, held := lookPins(t, w.nodes[role].r, stream, 100); held && role == roleC {
				t.Fatalf("C pins A's stream under the installed authority: %s", why)
			}
		}
		w.lookOn()
		if !w.begin() {
			t.Fatal("the successor does not begin")
		}
		from, why, held := lookPins(t, w.nodes[roleB].r, stream, 100)
		switch {
		case lostDisk && !held:
			t.Log("N1, under the successor too: the end that the launch noted for the empty copy stays, so it pins nothing of the old stream")
		case !held || from != 0 || !strings.Contains(why, "another authority"):
			t.Fatalf("under the successor the other launch pins %v from %d (%s)", held, from, why)
		}
	}
}

// lookOpenSlot makes a world with rights in which an own write of A stands still with its
// slot open: the messages between A and B are lost behind the first cut that leaves it so.
func lookOpenSlot(t *testing.T, seed uint64) (r *runWorld, w ownAsk) {
	t.Helper()
	for cut := 0; cut < 64; cut++ {
		r = newRunWorldWith(t, seed, func(_ int, c *RoleConfig) {
			c.planner = resumingPlanner
			withRunRights(c)
		})
		r.readyChecked()
		r.cutAfter(cut)
		w = r.asks("own")
		h, open := r.closure().machine.Holder()
		if open && !r.closure().machine.RunSlot() && h.Launch == r.nodes[roleA].launch && w.status().State != origin.Replied {
			return r, w
		}
	}
	t.Fatal("no cut leaves an own slot open")
	return nil, w
}

// lookAt is one look at the holder at the time now, and what A then says of its partner.
func lookAt(t *testing.T, r *runWorld, now time.Time) error {
	t.Helper()
	if err := r.closure().checkHolder(func() time.Time { return now }, time.Hour); err != nil {
		t.Logf("the look says: %v", err)
	}
	return r.nodes[roleA].r.PartnerWait()
}

// A's wait for its partner against what is so. It is named only from looks: with a slot
// open and no look, as on an A without the client path, nothing is named however long the
// writer hangs (N2). It is named after two looks that are the holder's wait apart, and not
// before. Once the write went through, the name stays until the next look and is gone with
// it: nobody waits then, and the status is one look old.
func TestLook3cP4TheWaitForThePartnerAndTheLooks(t *testing.T) {
	r, w := lookOpenSlot(t, 243)
	a := r.nodes[roleA].r
	if wait := a.PartnerWait(); wait != nil {
		t.Fatalf("without a look A names: %v", wait)
	}
	t.Log("N2: with an own slot open and no look at the holder A names no wait for its partner; only the client path looks by the clock")
	at := time.Unix(1700000000, 0).UTC()
	if wait := lookAt(t, r, at); wait != nil {
		t.Fatalf("at the first look: %v", wait)
	}
	if wait := lookAt(t, r, at.Add(slotHolderWait-time.Nanosecond)); wait != nil {
		t.Fatalf("one nanosecond before the holder's wait: %v", wait)
	}
	wait := lookAt(t, r, at.Add(slotHolderWait))
	if wait == nil || !strings.Contains(wait.Error(), "WAITING(owner-partner)") || !strings.Contains(wait.Error(), r.nodes[roleB].launch.Node.String()) {
		t.Fatalf("after the holder's wait A says: %v", wait)
	}
	if err := a.RestartWait(); err != nil {
		t.Fatalf("A names a wait that only a restart ends: %v", err)
	}
	r.net.lose.set(nil)
	r.reopen()
	if s := w.status(); !effect(s) || !r.shows("own") {
		t.Fatalf("with the messages back the write is %+v", s)
	}
	if _, open := r.closure().machine.Holder(); open {
		t.Fatal("the slot is still open")
	}
	if a.PartnerWait() == nil {
		t.Log("the name is gone without a look")
	} else {
		t.Log("the write went through and A still names the wait until its next look: one look old, as the text says")
	}
	if wait := lookAt(t, r, at.Add(2*slotHolderWait)); wait != nil {
		t.Fatalf("nobody waits, a look was taken, and A names: %v", wait)
	}
	r.carriersWell()
}

// The wait for the partner at an A that is stopped. The wait is named, then the
// sequencer's right is stopped. No look goes through any more, so what PartnerWait says
// stays as it was: it still says that a B with room ends the wait, beside RestartWait,
// which says that A's own origin is gated for good (N3).
func TestLook3cP4TheWaitForThePartnerAtAStoppedA(t *testing.T) {
	r, _ := lookOpenSlot(t, 244)
	a := r.nodes[roleA].r
	at := time.Unix(1700000000, 0).UTC()
	if wait := lookAt(t, r, at); wait != nil {
		t.Fatalf("at the first look: %v", wait)
	}
	if lookAt(t, r, at.Add(slotHolderWait)) == nil {
		t.Fatal("A does not name the wait")
	}
	stopAll(t, a, fence.SequencerGate)
	r.net.settle()
	partner := lookAt(t, r, at.Add(time.Hour))
	restart := a.RestartWait()
	if restart == nil {
		t.Fatal("a stopped A with an own slot open names no wait that a restart ends")
	}
	if partner == nil {
		t.Log("N3 is cured: a stopped A names the restart alone")
		return
	}
	t.Logf("N3: a stopped A names both. The restart: %v. The partner, unchanged by the look an hour later: %v", restart, partner)
}
