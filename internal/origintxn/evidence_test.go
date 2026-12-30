package origintxn

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// ended returns a world in which every request of c got its answer, and A died
// behind that.
func ended(t testing.TB, c scenario) *world {
	t.Helper()
	w := c.begin(t)
	w.settle()
	if len(w.told) != int(c.last) {
		t.Fatalf("%d answers", len(w.told))
	}
	w.crash(w.la)
	return w
}

// kept reports whether every answer w gave is in r.
func (w *world) kept(r *Recovered) error {
	found := map[record.RequestID]RecoveredTransaction{}
	for _, x := range r.Transactions() {
		found[x.ID.Request] = x
	}
	for rid, reply := range w.told {
		if x := found[rid]; x.Outcome == nil || x.Outcome.Outcome != reply.Outcome.Outcome {
			return fmt.Errorf("request %d was answered %d, recovered as %+v", rid.Number, reply.State, x.Outcome)
		}
	}
	return nil
}

func journalOf(t testing.TB, in RecoverInput, node record.UUID) *Journal {
	t.Helper()
	i := slices.IndexFunc(in.Journals, func(j Journal) bool { return j.Node == node })
	if i < 0 {
		t.Fatal("no journal")
	}
	return &in.Journals[i]
}

// A journal that lost its tail looks like a shorter history: an answered COMMIT
// would become an ABORT. Its memory holder may still know better, so recovery
// waits for what it retained, or for the proof that it is gone.
func TestRecoverWaitsForTheHoldersCopyOfALostTail(t *testing.T) {
	t.Parallel()
	c := scenarios[1] // through A, so that B is the holder
	w := ended(t, c)
	whole := w.logs[w.la].durable
	in := w.input(w.next(w.la, w.lb))
	for lost := range len(whole) + 1 {
		journalOf(t, in, w.la.Node).Frames = whole[:len(whole)-lost]
		alone := in
		alone.Equivalents = nil
		if _, err := Recover(alone); !errors.Is(err, ErrWaiting) {
			t.Fatalf("%d frames lost, B not asked: %v, want waiting", lost, err)
		}
		r, err := Recover(in)
		if err != nil {
			t.Fatalf("%d frames lost, with B's copy: %v", lost, err)
		}
		if err := w.kept(r); err != nil {
			t.Fatalf("%d frames lost, with B's copy: %v", lost, err)
		}
		alone.Gone = append(slices.Clone(in.Gone), w.a.OwnerPartner)
		if r, err := Recover(alone); lost == 0 && (err != nil || w.kept(r) != nil) {
			t.Fatalf("the whole journal, B gone: %v", err)
		}
	}
}

// The other side of the slot rule: A holds the copies of every other origin.
func TestRecoverWaitsForASurvivingSequencersCopies(t *testing.T) {
	w := scenarios[0].begin(t)
	w.settle()
	in := w.input(w.next(w.la, w.lc)) // A lives on with a new partner
	if r, err := Recover(in); err != nil || w.kept(r) != nil {
		t.Fatal(err)
	}
	for i, e := range in.Equivalents {
		less := in
		less.Equivalents = slices.Delete(slices.Clone(in.Equivalents), i, i+1)
		if _, err := Recover(less); !errors.Is(err, ErrWaiting) {
			t.Errorf("without the copy for %x: %v, want waiting", e.Missing[:1], err)
		}
	}
	if len(in.Equivalents) != 4 {
		t.Errorf("%d copies", len(in.Equivalents))
	}
}

// A result proves that its slot had a choice. If that is not there the journal
// has a hole, also at its very end.
func TestRecoverRefusesAResultWithoutItsChoice(t *testing.T) {
	c := scenarios[0]
	c.last = 1
	w := ended(t, c)
	in := w.input(w.next(w.la, w.lb))
	whole := slices.Clone(journalOf(t, in, w.lw.Node).Frames)
	hash, err := record.NormalAuthorityHash(w.a)
	if err != nil {
		t.Fatal(err)
	}
	holes := 0
	for i, raw := range whole {
		d, err := decode(raw)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := d.rec.Payload.(record.OriginChoice); !ok {
			continue
		}
		for name, frames := range map[string][][]byte{
			"choice":              slices.Concat(whole[:i], whole[i+1:]),
			"fragment and choice": slices.Concat(whole[:i-1], whole[i+1:]),
			"fragment":            slices.Concat(whole[:i-1], whole[i:]),
		} {
			holes++
			journalOf(t, in, w.lw.Node).Frames = frames
			if _, err := Recover(in); !errors.Is(err, ErrWaiting) {
				t.Errorf("frame %d of %d: no %s: %v, want waiting", i, len(whole), name, err)
			}
			filled := in
			filled.Equivalents = append(slices.Clone(in.Equivalents), Equivalent{Authority: hash, Holder: w.a.Sequencer, Missing: w.lw.Node, Frames: whole})
			if r, err := Recover(filled); err != nil || w.kept(r) != nil {
				t.Errorf("frame %d: no %s, the copy has it: %v", i, name, err)
			}
		}
	}
	if holes < 40 {
		t.Fatalf("only %d holes", holes)
	}
}

func TestRecoverRefusesADamagedCopy(t *testing.T) {
	w := ended(t, scenarios[1])
	w.gone[w.la.Node] = true // B's copy is all there is
	if err := w.recover(w.lb, w.lc); err != nil {
		t.Fatal(err)
	}
	w.settle()
	w.crash(w.lb)
	in := w.input(w.next(w.lc, w.lb))
	if r, err := Recover(in); err != nil || w.kept(r) != nil {
		t.Fatal(err)
	}
	first, err := record.NormalAuthorityHash(in.Predecessors[0])
	if err != nil {
		t.Fatal(err)
	}
	second, err := record.NormalAuthorityHash(in.Predecessors[1])
	if err != nil {
		t.Fatal(err)
	}
	at := slices.IndexFunc(in.Equivalents, func(e Equivalent) bool { return e.Authority == first && e.Missing == w.la.Node })
	full := in.Equivalents[at]
	for i, raw := range full.Frames {
		d, err := decode(raw)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := d.rec.Payload.(record.OriginFragment); !ok {
			continue
		}
		in.Equivalents[at].Frames = slices.Concat(full.Frames[:i], full.Frames[i+1:])
		if _, err := Recover(in); !errors.Is(err, ErrWaiting) {
			t.Errorf("without the fragment at %d: %v, want waiting", i, err)
		}
	}
	in.Equivalents[at] = full
	for name, authority := range map[string]record.Hash{"the next": second, "an unknown": {1}} {
		other := in
		other.Equivalents = append(slices.Clone(in.Equivalents), Equivalent{Authority: authority, Holder: memoryHolder(in.Predecessors[1], w.la.Node), Missing: w.la.Node, Frames: full.Frames})
		if _, err := Recover(other); !errors.Is(err, ErrContradiction) {
			t.Errorf("the copy under %s authority's name: %v, want a contradiction", name, err)
		}
	}
}

func TestRecoverRefusesEvidenceThatNamesTheWrongSlot(t *testing.T) {
	w := ended(t, scenarios[1])
	in := w.input(w.next(w.la, w.lb))
	in.Equivalents = append(in.Equivalents, Equivalent{Authority: record.Hash{1}, Missing: w.lw.Node}) // no frame gives it away
	if _, err := Recover(in); !errors.Is(err, ErrContradiction) {
		t.Errorf("an empty copy for an unknown authority: %v", err)
	}

	in = w.input(w.next(w.la, w.lb))
	in.Equivalents, in.Gone = nil, append(in.Gone, w.lb)
	j := journalOf(t, in, w.la.Node)
	at, choice, forged := -1, decoded{}, record.OriginChoice{}
	for i, raw := range j.Frames {
		d, err := decode(raw)
		if err != nil {
			t.Fatal(err)
		}
		if p, ok := d.rec.Payload.(record.OriginChoice); ok {
			at, choice, forged = i, d, p
		}
	}
	forged.Slot.Serial++
	writer := NewStreams(choice.ref.Creator, w.journals)
	var raw []byte
	for n := uint64(0); n <= choice.ref.Sequence; { // behind everything in the journal
		var ref record.NormalRef
		var err error
		if raw, ref, err = writer.encode(choice.ref.Stream.Volume, choice.rec.Operation, forged); err != nil {
			t.Fatal(err)
		}
		n = ref.Sequence
	}
	j.Frames = append(slices.Concat(j.Frames[:at], j.Frames[at+1:]), raw)
	if _, err := Recover(in); !errors.Is(err, ErrContradiction) {
		t.Errorf("a choice for another slot than its grant's: %v", err)
	}
}

// What a holder hands out is every choice it accepted, whole.
func TestSealedCopyHasFragmentChoiceAndResult(t *testing.T) {
	w := ended(t, scenarios[1])
	frames, err := w.mem[w.lb].Seal()
	if err != nil {
		t.Fatal(err)
	}
	parts := map[string]map[record.NormalRef]bool{"choice": {}, "fragment": {}, "result": {}}
	for _, raw := range frames {
		d, err := decode(raw)
		if err != nil {
			t.Fatal(err)
		}
		switch p := d.rec.Payload.(type) {
		case record.OriginFragment:
			g, err := decodeGrant(p.GrantBytes)
			if err != nil {
				t.Fatal(err)
			}
			parts["fragment"][g.ref] = true
		case record.OriginChoice:
			parts["choice"][p.Grant] = true
		case record.NormalResult:
			parts["result"][p.Grant] = true
		}
	}
	for _, ref := range w.seq.Issued() {
		for name, have := range parts {
			if !have[ref] {
				t.Errorf("no %s of the grant of kind %d", name, ref.Kind)
			}
		}
	}
}

// The next chain names every slot below it, so none can change unseen.
func TestTheBaselineBindsTheWholeHistory(t *testing.T) {
	w := ended(t, scenarios[0])
	in := w.input(w.next(w.la, w.lb))
	chains, _, err := readLineages(in)
	if err != nil {
		t.Fatal(err)
	}
	c := chains[0]
	if err := c.resolve(in, in.Baseline); err != nil {
		t.Fatal(err)
	}
	seen := map[record.Hash]string{c.digest(in.Baseline): "unchanged"}
	last := len(c.cut) - 1
	for n := range c.cut { // the digest at a slot is enough to go on behind it
		below := *c
		below.cut = c.cut[:n]
		if digestSlots(below.digest(in.Baseline), c.cut[n:]) != c.digest(in.Baseline) {
			t.Fatalf("another digest when it goes on behind slot %d", n)
		}
	}
	for name, edit := range map[string]func(*lineage, *record.Hash){
		"another baseline":  func(_ *lineage, b *record.Hash) { b[0]++ },
		"another authority": func(l *lineage, _ *record.Hash) { l.hash[0]++ },
		"another outcome":   func(l *lineage, _ *record.Hash) { l.cut[last].Outcome = selection.OutcomeNoEffect },
		"another grant":     func(l *lineage, _ *record.Hash) { l.cut[last].Grant.SHA256[0]++ },
		"another serial":    func(l *lineage, _ *record.Hash) { l.cut[last].Serial++ },
		"a slot less":       func(l *lineage, _ *record.Hash) { l.cut = l.cut[:last] },
	} {
		other, baseline := *c, in.Baseline
		other.cut = slices.Clone(c.cut)
		edit(&other, &baseline)
		h := other.digest(baseline)
		if old, ok := seen[h]; ok {
			t.Errorf("%s: the same digest as %s", name, old)
		}
		seen[h] = name
	}
}

func TestFoldRefusesAResultThatReversesADecision(t *testing.T) {
	for _, c := range []struct {
		name    string
		in      scenario
		action  selection.TxnAction
		commit  bool
		allowed bool
	}{
		{"COMMITTED after COMMIT", scenarios[0], selection.TxnResume, true, true},
		{"COMMITTED after ABORT", scenarios[0], selection.TxnResume, false, false},
		{"COMMITTED where only an ABORT is left", scenarios[0], selection.TxnAbort, false, false},
		{"ABORTED after ABORT", scenarios[2], selection.TxnResume, false, true},
		{"ABORTED where only an ABORT is left", scenarios[2], selection.TxnAbort, false, true},
		{"ABORTED after COMMIT", scenarios[2], selection.TxnResume, true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := ended(t, c.in)
			in := w.input(w.next(w.la, w.lb))
			chains, _, err := readLineages(in)
			if err != nil {
				t.Fatal(err)
			}
			if err := chains[0].resolve(in, in.Baseline); err != nil {
				t.Fatal(err)
			}
			r := &Recovered{frames: map[record.NormalRef][]byte{}}
			if err := r.fold(chains[0]); err != nil {
				t.Fatal(err)
			}
			i := slices.IndexFunc(r.transactions, func(x *RecoveredTransaction) bool { return x.ID.Request.Number == 2 })
			x := *r.transactions[i]
			x.Outcome, x.Action, x.Commit = nil, c.action, c.commit
			if err := r.terminal(chains[0], &x, x.Result); (err == nil) != c.allowed || err != nil && !errors.Is(err, ErrContradiction) {
				t.Fatal(err)
			}
		})
	}
}

func TestAHistoryStartsOneSuccessor(t *testing.T) {
	w := decided(t, scenarios[0])
	w.crash(w.la)
	next := w.next(w.la, w.lb)
	r, err := Recover(w.input(next))
	if err != nil {
		t.Fatal(err)
	}
	if err := w.install(next, r); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Authority: next, Streams: w.org[w.la].streams, Journals: w.journals, Planner: w.planner, Domains: w.domains, Order: w.order, Gate: w.order}
	if s, err := NewSuccessor(cfg, r); !errors.Is(err, ErrStarted) || s != nil {
		t.Fatalf("a second successor: %v", err)
	}
	w.finish(t)
	hash, err := record.NormalAuthorityHash(next)
	if err != nil {
		t.Fatal(err)
	}
	if held, err := HoldsAuthority(w.logs[w.la].durable, hash); err != nil || !held {
		t.Fatalf("its frames are not found: %v", err)
	}
	if held, err := HoldsAuthority(w.logs[w.lw].durable, hash); err != nil || held {
		t.Fatalf("found in a journal of older authorities: %v", err)
	}
	for i, raw := range w.logs[w.la].durable { // each kind alone is enough
		if held, err := HoldsAuthority([][]byte{raw}, hash); err != nil || !held {
			t.Fatalf("frame %d is not found: %v", i, err)
		}
	}
	if _, err := HoldsAuthority([][]byte{{1, 2, 3}}, hash); err == nil {
		t.Fatal("an unreadable frame passes")
	}
}

// A recovered claim is a claim from the successor's first moment, also when A
// is still the same launch and only its partner changed.
func TestASuccessorReportsRecoveredClaims(t *testing.T) {
	t.Parallel()
	for _, crash := range []bool{true, false} {
		probe := scenarios[1].begin(t)
		open := 0
		for _, at := range probe.states(probe.choices) {
			w := scenarios[1].begin(t)
			w.advance(at)
			if crash {
				w.crash(w.la)
			}
			if err := w.recover(w.la, w.lc); err != nil {
				t.Fatalf("crash %v, message %d: %v", crash, at, err)
			}
			for rid := range w.seq.txns {
				p, _ := w.seq.Progress(rid)
				if !p.Claimed || (p.Reply.Outcome == nil) != (p.Stage != 0) {
					t.Fatalf("crash %v, message %d: request %d: %+v", crash, at, rid.Number, p)
				}
				if p.Reply.Outcome == nil {
					open++
				}
			}
		}
		if open < 10 {
			t.Fatalf("only %d open requests", open)
		}
	}
}
