package normalnode

import (
	"strings"
	"testing"
)

// N1 of the review of r15 4d-4g3c part 2j: a launch of B's node that finds its
// copy of A's stream empty at its first look must not go without a pin
// afterwards. The frames that fill the copy later include slots that the
// launch before released.

func TestALaunchThatFoundAsStreamEmptyStillPinsWhatItCopiesLater(t *testing.T) {
	w := newReleasedWorld(t, 245)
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
	if err := b.Install(first); err != nil {
		t.Fatalf("the old authority on another launch of B's node: %v", err)
	}
	if from, why, held := lookPins(t, b, stream, 0); held {
		t.Fatalf("an empty copy is pinned from %d (%s)", from, why)
	}
	from, why, held := lookPins(t, b, stream, 250)
	if !held || from != 0 || !strings.Contains(why, "does not know what was released") {
		t.Fatalf("after an empty first look the copy that ends at 250 is pinned %v from %d (%s)", held, from, why)
	}
}

// Negative: C never pins A's stream, even after it first saw that copy empty.
func TestCDoesNotPinAsStreamAfterAnEmptyFirstLook(t *testing.T) {
	w := newReleasedWorld(t, 246)
	first := w.authority
	write := w.asks("own")
	if s := write.status(); !effect(s) {
		t.Fatalf("the own write: %+v", s)
	}
	if held, receipts := w.release(); held != 0 || receipts != 1 {
		t.Fatalf("B holds %d slots and has %d receipts", held, receipts)
	}
	oldA := w.nodes[roleA]
	stream := originStream(first, oldA.launch.Node, oldA.r.roles.cfg.Journal)
	c := w.nodes[roleC].r
	if from, why, held := lookPins(t, c, stream, 0); held {
		t.Fatalf("C pins an empty copy of A's stream from %d (%s)", from, why)
	}
	if from, why, held := lookPins(t, c, stream, 250); held {
		t.Fatalf("C pins A's stream after an empty first look from %d (%s)", from, why)
	}
}
