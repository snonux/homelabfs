package sequencer_test

import (
	"fmt"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// The attacks of the independent review of the proof of a checkpoint of any authority (r15).

// F1, failed on 1775f9030. An A that ended before its first grant has no serial. The chain behind it is as true as
// any other, so its next handoff goes over.
func TestReviewHandoffBehindAnAuthorityWithoutAGrant(t *testing.T) {
	h := newHandover(t, true)
	h.take(h.accept)
	h.moreWork(20)
	w := h.w
	for _, a := range []int{inA, inC} { // the first of the two gives out nothing
		w.crash(w.node(w.authority.Sequencer))
		if err := w.takeover(a, inB); err != nil {
			t.Fatal(err)
		}
	}
	h.moreWork(22)
	h.export()
	h.w.fresh = func(m *sequencer.Machine, in origintxn.RecoverInput, r *origintxn.Recovered) error {
		c, err := h.capture(h.view(in.Predecessors[len(in.Predecessors)-1]), r)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := record.EncodeMixedClosureCheckpoint(c); err != nil {
			t.Fatalf("the true facts have no bytes: %v, serials %+v", err, c.Mixed.Highest)
		}
		h.in = h.input(in, r)
		return h.accept(m)
	}
	if err := w.takeover(inA, inB); err != nil {
		t.Fatal(err)
	}
	if _, ok := w.machine.ImportedCheckpoint(); !ok {
		t.Fatal("nothing was imported")
	}
}

// reviewChain is three authorities. The first leaves a floor, a CLOSED session, a refusal
// and a declined write, the second goes on, and an A that died left an unchosen slot.
func reviewChain(t *testing.T) *handover {
	t.Helper()
	w := reviewWorld(t)
	o := w.nodes[inO1]
	w.plans.reject = fsapi.TransactionCode(1)
	w.rename(o, 2)
	w.settle()
	w.plans.reject = 0
	if err := w.seq.RetireSession(o.launch, w.op(o), w.session, 1); err != nil {
		t.Fatal(err)
	}
	w.settle()
	other := w.session
	other.Nonce = uid(62)
	if err := w.seq.OpenSession(o.launch, w.op(o), other, record.Credentials{UID: 1000, GID: 1000}); err != nil {
		t.Fatal(err)
	}
	w.settle()
	if err := w.seq.CloseSession(o.launch, w.op(o), other); err != nil {
		t.Fatal(err)
	}
	w.settle()
	w.reviewDecline(w.nodes[inO2])
	h := &handover{w: w}
	h.export()
	h.take(h.accept)
	h.moreWork(20)
	w.write(w.nodes[inO1])
	if e, err := w.machine.Step(t.Context()); err != nil || e.Kind != sequencer.Granted {
		t.Fatalf("%+v %v", e, err)
	}
	w.crash(w.node(w.authority.Sequencer))
	if err := w.takeover(inA, inB); err != nil {
		t.Fatal(err)
	}
	h.moreWork(22)
	h.export()
	return h
}

// Each fact that an earlier authority left, changed alone, is refused by the recovery
// itself: no check of the import stands before it here.
func TestReviewEveryFactOfAnEarlierAuthorityIsProven(t *testing.T) {
	h := reviewChain(t)
	h.takeAt(inC, inB, func(m *sequencer.Machine) error {
		good := *h.in.Mixed
		if len(good.Sessions) != 2 || len(good.Highest) != 3 || len(good.Affinity) != 2 {
			t.Fatalf("facts %+v", good)
		}
		closed := slices.IndexFunc(good.Sessions, func(s record.MixedSession) bool { return s.Closed != nil })
		cases := map[string]func(*record.MixedChain){
			"a CLOSED session is open": func(c *record.MixedChain) { c.Sessions[closed].Closed = nil },
			"no CLOSED session":        func(c *record.MixedChain) { c.Sessions = slices.Delete(c.Sessions, closed, closed+1) },
			"another tombstone":        func(c *record.MixedChain) { c.Sessions[closed].Closed = &c.Affinity[0] },
			"no floor":                 func(c *record.MixedChain) { c.Sessions[1-closed].Floors = nil },
			"a higher floor":           func(c *record.MixedChain) { c.Sessions[1-closed].Floors[0].Floor++ },
			"other credentials":        func(c *record.MixedChain) { c.Sessions[1-closed].Creds.UID++ },
			"no affinity":              func(c *record.MixedChain) { c.Affinity = nil },
			"the affinity in disorder": func(c *record.MixedChain) { slices.Reverse(c.Affinity) },
			"the answers in disorder":  func(c *record.MixedChain) { slices.Reverse(c.Answers) },
			"a refusal is another":     func(c *record.MixedChain) { c.Answers[1].Outcome.Code++ },
			"an identity of another":   func(c *record.MixedChain) { c.Identities[0].Origin.Incarnation[0] ^= 1 },
			"an answer twice":          func(c *record.MixedChain) { c.Answers = append(c.Answers, c.Answers[0]) },
			"an answered one is open": func(c *record.MixedChain) {
				c.Open = []record.MixedOpen{{ID: c.Answers[0].ID, Operation: c.Identities[0].Operation}}
			},
			"the history of the start": func(c *record.MixedChain) { c.History = h.in.Predecessor.FenceLineage[0] },
			"two serials are exchanged": func(c *record.MixedChain) {
				c.Highest[0].Serial, c.Highest[1].Serial = c.Highest[1].Serial, c.Highest[0].Serial
			},
		}
		for i := range good.Highest {
			cases[fmt.Sprintf("serial %d lower", i)] = func(c *record.MixedChain) { c.Highest[i].Serial-- }
			cases[fmt.Sprintf("serial %d higher", i)] = func(c *record.MixedChain) { c.Highest[i].Serial++ }
			cases[fmt.Sprintf("serial %d missing", i)] = func(c *record.MixedChain) { c.Highest = slices.Delete(c.Highest, i, i+1) }
		}
		for name, edit := range cases {
			raw, err := record.EncodeMixedClosureCheckpoint(record.MixedClosureCheckpoint{Manifest: h.in.Image, Mixed: good})
			if err != nil {
				t.Fatal(err)
			}
			c, err := record.DecodeMixedClosureCheckpoint(raw)
			if err != nil {
				t.Fatal(err)
			}
			edit(&c.Mixed)
			if _, err := record.EncodeMixedClosureCheckpoint(c); err != nil {
				t.Errorf("%s: the case needs valid bytes: %v", name, err)
			}
			if err := h.in.VerifyMixed(c); err == nil {
				t.Errorf("%s: accepted", name)
			}
		}
		return h.accept(m)
	})
}
