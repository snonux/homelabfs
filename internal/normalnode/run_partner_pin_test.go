package normalnode

import (
	"context"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/retention"
)

// Tests of the pin of B's copy of A's stream (part 9 of the transactions, item 4).

// pinnedFrom is the one pin of node on A's own stream; held is false if there is none.
func (r *runWorld) pinnedFrom(node int) (from uint64, id string, held bool) {
	r.t.Helper()
	a := r.nodes[roleA]
	pins := r.nodes[node].r.partnerPins(originStream(r.authority, a.launch.Node, a.r.roles.cfg.Journal))
	if len(pins) > 1 {
		r.t.Fatalf("%d pins on one stream: %+v", len(pins), pins)
	}
	if len(pins) == 0 {
		return 0, "", false
	}
	if pins[0].Category != retention.CategoryRecovery || pins[0].Stream.Origin != a.launch.Node {
		r.t.Fatalf("the pin is %+v", pins[0])
	}
	return pins[0].From, pins[0].ID, true
}

// B pins its copy of A's stream from the first frame of the oldest own slot of A that it
// released, and from nowhere before it released one: what its ordinary role holds is in its
// RAM and in its seal. A later release does not move the pin up, a seal does not lift it,
// and only B has it, and only on A's stream.
func TestBPinsItsCopyOfAsStreamFromTheOldestReleasedSlot(t *testing.T) {
	r := newRunWorldWith(t, 181, func(role int, c *RoleConfig) {
		if role == roleB {
			c.holds = func(context.Context, []record.NormalRef) error { return nil }
		}
	})
	r.ready()
	first := r.asks("first")
	if err := r.published(first, "first"); err != nil {
		t.Fatal(err)
	}
	if from, id, held := r.pinnedFrom(roleB); held {
		t.Fatalf("before a release B pins from %d (%s)", from, id)
	}
	var fragment record.NormalRef
	for _, h := range r.partner().Writes().Retained() {
		if h.Grant != *first.status().Grant {
			continue
		}
		var err error
		if fragment, err = record.NormalReference(h.Fragment); err != nil {
			t.Fatal(err)
		}
	}
	if fragment.Sequence == 0 {
		t.Fatal("B's role does not hold the first write")
	}
	b := r.nodes[roleB].r
	release := func() {
		if mine, err := b.releaseOwn(); !mine || err != nil {
			t.Fatalf("B's release: %v, %v", mine, err)
		}
	}
	release()
	pinned := func(when string) {
		t.Helper()
		from, id, held := r.pinnedFrom(roleB)
		if !held || from != fragment.Sequence || !strings.Contains(id, "own writes of A") {
			t.Fatalf("%s B pins %v from %d (%s); the first released fragment is frame %d", when, held, from, id, fragment.Sequence)
		}
	}
	pinned("behind the release")
	if err := r.published(r.asks("second"), "second"); err != nil {
		t.Fatal(err)
	}
	release()
	pinned("behind the second release")
	if _, err := b.roles.partners.Seal(b.hash); err != nil {
		t.Fatal(err)
	}
	pinned("behind the seal")
	for _, node := range []int{roleA, roleC} {
		if from, id, held := r.pinnedFrom(node); held {
			t.Fatalf("node %d pins A's stream from %d (%s)", node, from, id)
		}
	}
	c := r.nodes[roleC]
	if pins := b.partnerPins(originStream(r.authority, c.launch.Node, c.r.roles.cfg.Journal)); len(pins) != 0 {
		t.Fatalf("B pins its copy of C's stream: %+v", pins)
	}
	other := originStream(r.authority, r.nodes[roleA].launch.Node, r.nodes[roleA].r.roles.cfg.Journal)
	other.Epoch++
	if pins := b.partnerPins(other); len(pins) != 1 || pins[0].From != 0 || !strings.Contains(pins[0].ID, "another authority") {
		t.Fatalf("a copy of a stream of another authority: %+v", pins)
	}
}

// The trim of B's copy of A's stream takes the pin. A B with runs that has no roles under
// the installed authority does not know what was released: it trims nothing of that copy,
// and the pass says why. Without runs, as every daemon is, the same copy is trimmed.
func TestTheTrimOfBsCopyOfAsStreamTakesThePin(t *testing.T) {
	for _, runs := range []bool{true, false} {
		w := newTrimWorld(t, 360)
		s := w.own(roleA).Stream()
		if !runs {
			w.finish(s)
			continue
		}
		b := w.w.nodes[roleB].r
		named := false
		for range 12 {
			b.roles.cfg.runs = &runsConfig{} // only for the pass: A's frames go the old way
			p := w.pass(s)
			b.roles.cfg.runs = nil
			for _, reason := range p.blocked {
				named = named || reason.Stream == s && strings.Contains(reason.ID, "own writes of A")
			}
			w.tick()
		}
		if w.trimmed(s) || !named {
			t.Fatalf("B with runs and without roles: trimmed %v, the pin named %v", w.trimmed(s), named)
		}
	}
}
