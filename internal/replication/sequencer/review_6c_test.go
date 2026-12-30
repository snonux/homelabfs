package sequencer_test

import (
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// Review of r15 slice 6c.

// A handoff whose image is a start of version 2 is refused, or whoever serves over the new Machine
// gets its operations too. ImportedCheckpoint must not say nothing of them and call that the chain.
func TestReview6cAHandoffOfAStart(t *testing.T) {
	h := newHandover(t, true)
	names := 0
	h.w.fresh = func(m *sequencer.Machine, evidence origintxn.RecoverInput, r *origintxn.Recovered) error {
		h.in = h.input(evidence, r)
		facts, err := r.StartFacts(h.transfer.Cut, startImages)
		if err != nil {
			return err
		}
		names = len(facts.Identities)
		c, err := closure.CaptureMixed(h.view(h.in.Predecessor), mixedMeta(), facts)
		if err != nil {
			return err
		}
		if h.in.Projection, err = record.MixedClosureCheckpointDigest(c); err != nil {
			return err
		}
		h.in.Image, h.in.Mixed = c.Manifest, &c.Mixed
		return h.accept(m)
	}
	if err := h.w.takeover(inC, inB); err != nil {
		if names == 0 {
			t.Fatal(err)
		}
		if !strings.Contains(err.Error(), "is a start") {
			t.Fatal(err)
		}
		return // it is refused
	}
	if c, ok := h.w.machine.ImportedCheckpoint(); !ok || len(c.Mixed.Identities) != names {
		t.Errorf("a handoff of version %d is taken, and its checkpoint has %d operations of %d", c.Mixed.Version, len(c.Mixed.Identities), names)
	}
}

// A start whose table is another one of the same length, or a part, or missing, is used nowhere.
func TestReview6cAnotherTableIsUsedNowhere(t *testing.T) {
	seen := 0
	takeoverWorld(t, func(w *crashWorld, in, whole origintxn.RecoverInput) {
		if len(in.Journals) != len(whole.Journals) {
			return
		}
		running := runningEvidence(t, in, 1)
		p, start := w.middle(in, 1)
		view := review6bView(t, running)
		var q origintxn.Prefix
		var facts record.MixedChain
		for k := p.Cut.Slot.Serial + 1; ; k++ { // a place behind it that is one
			x, ok := review6bAt(t, running, k)
			if !ok {
				break
			}
			if _, f, err := w.nextStart(view, running, x, start); err == nil {
				q, facts = from(x, start), f
			}
		}
		if facts.Start == nil {
			t.Fatal("no place behind the start")
		}
		ids := start.Checkpoint.Mixed.Identities
		other := ids[0]
		other.Origin.Incarnation[15] ^= 1
		for name, table := range map[string][]record.MixedIdentity{
			"another operation": append([]record.MixedIdentity{{Operation: record.UUID{0, 1}, Origin: ids[0].Origin}}, ids[1:]...),
			"another origin":    append([]record.MixedIdentity{other}, ids[1:]...),
			"one less":          ids[1:],
			"none":              nil,
			"another order":     append([]record.MixedIdentity{ids[1], ids[0]}, ids[2:]...),
		} {
			bad := *start
			bad.Checkpoint.Mixed.Identities = table
			if _, err := origintxn.Recover(w.trimmedTo(in, 1, &bad)); err == nil {
				t.Errorf("%s: a recovery begins there", name)
			}
			if _, err := origintxn.RecoverPrefix(behindIt(t, running, &bad), q); err == nil {
				t.Errorf("%s: a prefix begins there", name)
			}
			meta := mixedMeta()
			meta.Start = &bad.Checkpoint
			if _, err := closure.CaptureMixed(viewBehind(view, q), meta, facts); err == nil {
				t.Errorf("%s: a capture goes on from there", name)
			}
			if r, err := origintxn.RecoverPrefix(running, p); err != nil {
				t.Fatal(err)
			} else if s, err := r.StartInside(bad.Checkpoint); (err == nil) != (table == nil) {
				t.Errorf("%s: StartInside: %v", name, err)
			} else if err == nil && (!slices.Equal(s.Checkpoint.Mixed.Identities, ids) || s.Digest != start.Digest) {
				t.Errorf("%s: StartInside puts in another table", name)
			}
			seen++
		}
	})
	if seen < 4 {
		t.Fatal("too little was seen")
	}
}
