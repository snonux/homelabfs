package sequencer_test

import (
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/vfs"
)

// More than one handoff in a row (r15): the checkpoint of a later authority is proven over
// the journals of every authority before it, not only over its own.

// moreWork lets the present A answer transactions of others and of its own, and writes.
func (h *handover) moreWork(number uint64) {
	w := h.w
	w.t.Helper()
	w.settle()
	w.rename(w.nodes[inO2], number)
	w.write(w.nodes[inO1])
	w.settle()
	w.rename(w.node(w.authority.Sequencer), number+1)
	w.write(w.nodes[inO2])
	w.settle()
	for n := number; n < number+2; n++ {
		if w.told[n].Outcome == nil {
			w.t.Fatalf("request %d has no answer: %+v, %s", n, w.told[n], w.errs())
		}
	}
}

func (h *handover) accept(m *sequencer.Machine) error {
	h.fetch()
	return m.ImportTransfer(h.in)
}

// carries checks that the imported checkpoint has the whole chain and not the last link.
func (h *handover) carries() {
	w := h.w
	w.t.Helper()
	c, ok := w.machine.ImportedCheckpoint()
	if !ok || len(c.Mixed.Answers) != len(w.told) || len(c.Mixed.Sessions) != 1 || len(c.Mixed.Highest) != len(w.lineage)-1 || len(c.Mixed.Open) != 0 {
		w.t.Fatalf("imported %v at authority %d: %d answers of %d, %d sessions, serials %+v", ok, len(w.lineage), len(c.Mixed.Answers), len(w.told), len(c.Mixed.Sessions), c.Mixed.Highest)
	}
	w.rename(w.nodes[inO1], 1) // tell checks that the first authority's answer is the same still
	w.settle()
}

func TestHandoffsInARow(t *testing.T) {
	h := newHandover(t, true, inA)
	h.take(h.accept)
	h.carries()
	generation := h.transfer.Runs.Generation
	for i, to := range [][2]int{{inA, inB}, {inB, inC}, {inC, inA}} {
		h.moreWork(uint64(20 + 2*i))
		h.export()
		if h.transfer.Runs.Generation <= generation {
			t.Fatalf("handoff %d at generation %d after %d", i+2, h.transfer.Runs.Generation, generation)
		}
		generation = h.transfer.Runs.Generation
		h.takeAt(to[0], to[1], h.accept)
		h.carries()
	}
}

// An A that died between two handoffs left a slot that nobody chose. Its serial counts in
// the next checkpoint: no later generation may be one that it could have shown.
func TestHandoffAfterATakeover(t *testing.T) {
	h := newHandover(t, true)
	h.take(h.accept)
	h.moreWork(20)
	w := h.w
	w.write(w.nodes[inO1])
	granted := w.machine.Last().Slot.Serial + 1
	for range 5 {
		if e, err := w.machine.Step(t.Context()); err != nil {
			t.Fatal(err)
		} else if e.Kind == sequencer.Granted {
			break
		}
	}
	died, err := record.NormalAuthorityHash(w.authority)
	if err != nil {
		t.Fatal(err)
	}
	w.crash(w.node(w.authority.Sequencer))
	if err := w.takeover(inA, inB); err != nil {
		t.Fatal(err)
	}
	h.moreWork(22)
	h.export()
	h.takeAt(inC, inB, h.accept)
	h.carries()
	c, _ := w.machine.ImportedCheckpoint()
	if !slices.Contains(c.Mixed.Highest, record.AuthoritySerial{Authority: died, Serial: granted}) {
		t.Fatalf("serials %+v, want %d for the authority that died", c.Mixed.Highest, granted)
	}
}

// What the authorities before the last one left is in no frame of the manifest. Each fact
// of it that differs is refused, and the right input is taken after it.
func TestRefusedFactsOfEarlierAuthorities(t *testing.T) {
	h := newHandover(t, true)
	h.take(h.accept)
	first, err := record.NormalAuthorityHash(h.w.lineage[0])
	if err != nil {
		t.Fatal(err)
	}
	h.moreWork(20)
	h.export()
	at := func(m *record.MixedChain) *record.AuthoritySerial {
		return &m.Highest[slices.IndexFunc(m.Highest, func(s record.AuthoritySerial) bool { return s.Authority == first })]
	}
	cases := map[string]struct {
		want string
		edit func(*record.MixedChain)
	}{
		"a lower serial":  {"facts differ", func(m *record.MixedChain) { at(m).Serial-- }},
		"a higher serial": {"below a generation", func(m *record.MixedChain) { at(m).Serial++ }},
		"no serial": {"facts differ", func(m *record.MixedChain) {
			m.Highest = slices.DeleteFunc(m.Highest, func(s record.AuthoritySerial) bool { return s.Authority == first })
		}},
		"an authority that never was": {"below a generation", func(m *record.MixedChain) {
			m.Highest = append([]record.AuthoritySerial{{Authority: record.Hash{31: 1}, Serial: 1}}, m.Highest...)
		}},
		"no answer of the first":   {"facts differ", func(m *record.MixedChain) { m.Answers = m.Answers[1:] }},
		"no identity of the first": {"facts differ", func(m *record.MixedChain) { m.Identities = m.Identities[1:] }},
	}
	h.takeAt(inA, inB, func(m *sequencer.Machine) error {
		h.fetch()
		good := h.in
		for name, c := range cases {
			mixed := *good.Mixed
			mixed.Highest = slices.Clone(mixed.Highest)
			h.in = good
			h.in.Mixed = &mixed
			c.edit(&mixed)
			if h.in.Projection, err = record.MixedClosureCheckpointDigest(record.MixedClosureCheckpoint{Manifest: h.in.Image, Mixed: mixed}); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if err := m.ImportTransfer(h.in); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%s: %v", name, err)
			}
		}
		h.in = good
		return m.ImportTransfer(good)
	})
	h.carries()
}

// linkEnd is a checkpoint at the end of one authority, with what the recovery that
// followed it had.
type linkEnd struct {
	checkpoint record.MixedClosureCheckpoint
	at         int
	effects    int
}

// capturedEnd captures the last authority of in at its last selection. False if A died
// before its first grant, inside a slot or before the last result: that is no place for a
// checkpoint. Any other refusal fails the test.
func (w *crashWorld) capturedEnd(in origintxn.RecoverInput, r *origintxn.Recovered) (linkEnd, bool) {
	w.t.Helper()
	at := len(in.Predecessors) - 1
	a := in.Predecessors[at]
	var cut record.SelectedRef
	for _, s := range w.view(a, cut).Streams {
		for _, raw := range s.Frames {
			f, err := record.DecodeNormal(raw)
			if err != nil {
				w.t.Fatal(err)
			}
			if p, ok := f.Payload.(record.SlotSelection); ok && p.Slot.Serial > cut.Slot.Serial {
				ref, err := record.NormalReference(raw)
				if err != nil {
					w.t.Fatal(err)
				}
				cut = record.SelectedRef{Slot: p.Slot, Certificate: ref}
			}
		}
	}
	if cut.Slot.Serial == 0 {
		return linkEnd{}, false
	}
	c, err := closure.CaptureMixed(w.view(a, cut), mixedMeta(), r.CheckpointFacts(cut))
	if err == nil {
		in.Checkpoint = &c
		_, err = origintxn.Recover(in)
	}
	if err != nil {
		if !strings.Contains(err.Error(), "a capture inside a run") && !strings.Contains(err.Error(), "no result for its final selection") {
			w.t.Fatalf("the end of authority %d: %v", at, err)
		}
		return linkEnd{}, false
	}
	return linkEnd{c, at, len(r.Effects())}, true
}

// Chains of authorities that die at any point, also inside a run: the checkpoint at the end
// of each of them, once proven, is proven by every later recovery, at its own authority and
// with the same prefix of effects. The facts of another end of the chain never are.
func TestACheckpointOfAnyAuthorityStaysProven(t *testing.T) {
	later, open, crossed := 0, 0, 0
	for seed := range uint64(16) {
		r := rand.New(rand.NewPCG(seed, 17)) //nolint:gosec // a seeded history
		w := newCrashWorld(t, simulated(t, seed, vfs.Lose))
		w.ownWrites, w.others = true, true
		w.settle()
		w.setup(w.nodes[inO1])
		w.settle()
		var ends []linkEnd
		for link := range 4 {
			if r.IntN(5) > 0 { // else it dies at once
				w.write(w.nodes[inO2])
				w.settle()
				w.rename(w.nodes[inO1], uint64(link+1))
				for range r.IntN(80) {
					w.move()
				}
			}
			w.fresh = func(_ *sequencer.Machine, in origintxn.RecoverInput, now *origintxn.Recovered) error {
				for i, e := range ends {
					in.Checkpoint = &e.checkpoint
					got, err := origintxn.Recover(in)
					if err != nil {
						t.Fatalf("seed %d: the end of authority %d after %d: %v", seed, e.at, len(in.Predecessors), err)
					}
					if got.CheckpointAuthority() != e.at || got.CheckpointEffects() != e.effects || got.Baseline() != now.Baseline() || len(got.Effects()) != len(now.Effects()) {
						t.Fatalf("seed %d: the end of authority %d: at %d with %d effects, want %d", seed, e.at, got.CheckpointAuthority(), got.CheckpointEffects(), e.effects)
					}
					if i == 0 {
						continue
					}
					mixed := e.checkpoint
					mixed.Mixed = ends[i-1].checkpoint.Mixed
					mixed.Mixed.Place = mixed.Manifest.Cut
					in.Checkpoint = &mixed
					if _, err := origintxn.Recover(in); err == nil {
						t.Fatalf("seed %d: authority %d with the facts of an earlier end", seed, e.at)
					}
					crossed++
				}
				in.Checkpoint = nil
				if e, ok := w.capturedEnd(in, now); ok {
					ends = append(ends, e)
					if e.at > 0 {
						later++
					}
					open += len(e.checkpoint.Mixed.Open)
				}
				return nil
			}
			w.crash(w.node(w.authority.Sequencer))
			if err := w.takeover([]int{inC, inA}[link%2], inB); err != nil {
				t.Fatalf("seed %d: %v", seed, err)
			}
			if r.IntN(3) > 0 {
				w.settle()
			}
		}
	}
	t.Logf("%d ends of later authorities, %d with an open transaction, %d crossed", later, open, crossed)
	if later == 0 || open == 0 || crossed == 0 {
		t.Fatal("the histories do not show what the test is for")
	}
}
