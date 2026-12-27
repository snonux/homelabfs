package record

import (
	"bytes"
	"cmp"
	"maps"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// Independent review of VerifyJournalTxnGraph (r15): the graphs of the other tests, told
// again with A as the origin and B as the memory of every slot, and then without all that B
// accepted, which is what the journals of a chain of A's own work have.

func bStream(w *txnWorld, volume UUID) OriginStream {
	return w.stream(volume, w.a.OwnerPartner.Node, fixtureUUID(0xb1))
}

// asOwn rewrites every frame of w so that O is A and M is B. Refs, the grants in the
// fragments and the positions follow; a frame comes behind what it names.
func asOwn(t testing.TB, w *txnWorld) *txnWorld {
	t.Helper()
	out := newTxnWorld(t)
	renamed := map[NormalRef]NormalRef{}
	var tell func(NormalRef) NormalRef
	var change func(reflect.Value)
	change = func(v reflect.Value) {
		switch p := v.Addr().Interface().(type) {
		case *NormalRef:
			*p = tell(*p)
			return
		case *TxnSlot:
			p.Origin, p.OriginLaunch, p.Recipient = w.aStream(p.Origin.Volume), w.a.Sequencer, w.a.OwnerPartner
		case *MemoryAcceptance:
			p.Origin, p.Recipient = w.aStream(p.Origin.Volume), w.a.OwnerPartner
		case *OriginFragment:
			ref, err := NormalReference(p.GrantBytes)
			if err != nil {
				t.Fatal(err)
			}
			p.GrantBytes = bytes.Clone(out.frames[tell(ref)])
			return
		}
		switch v.Kind() {
		case reflect.Struct:
			for i := range v.NumField() {
				change(v.Field(i))
			}
		case reflect.Slice:
			if v.IsNil() || v.Type().Elem().Kind() == reflect.Uint8 {
				return
			}
			next := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
			reflect.Copy(next, v)
			for i := range next.Len() {
				change(next.Index(i))
			}
			v.Set(next)
			if refs, ok := v.Addr().Interface().(*[]NormalRef); ok {
				*refs = txnSortedRefs(*refs)
			}
		case reflect.Pointer:
			if !v.IsNil() {
				next := reflect.New(v.Type().Elem())
				next.Elem().Set(v.Elem())
				change(next.Elem())
				v.Set(next)
			}
		case reflect.Interface:
			if !v.IsNil() {
				next := reflect.New(v.Elem().Type())
				next.Elem().Set(v.Elem())
				change(next.Elem())
				v.Set(next.Elem())
			}
		}
	}
	tell = func(ref NormalRef) NormalRef {
		if next, ok := renamed[ref]; ok {
			return next
		}
		r, ok := w.records[ref]
		if !ok {
			t.Fatalf("a frame names %v, which is not there", ref)
		}
		change(reflect.ValueOf(&r.Payload).Elem())
		r.Stream, r.Creator = w.aStream(r.Stream.Volume), w.a.Sequencer
		if ref.Kind == NormalAcceptanceKind {
			r.Stream, r.Creator = bStream(w, r.Stream.Volume), w.a.OwnerPartner
			if m := r.Payload.(MemoryAcceptance); m.Phase > 1 {
				m.DurableThrough = m.Target.Sequence
				r.Payload = m
			}
		}
		renamed[ref] = out.add(t, r)
		return renamed[ref]
	}
	serial := func(ref NormalRef) uint64 {
		r := w.records[ref]
		for {
			if g, ok := grantOf(r); ok {
				return g.Slot.Serial
			}
			switch p := r.Payload.(type) {
			case OriginChoice:
				r = w.records[p.Grant]
			case MemoryAcceptance:
				r = w.records[p.Grant]
			case SlotSelection:
				r = w.records[p.Grant]
			case NormalResult:
				r = w.records[p.Grant]
			default:
				return 0
			}
		}
	}
	refs := slices.SortedFunc(maps.Keys(w.records), func(a, b NormalRef) int {
		return cmp.Or(cmp.Compare(serial(a), serial(b)), bytes.Compare(a.SHA256[:], b.SHA256[:]))
	})
	for _, ref := range refs {
		tell(ref)
	}
	out.serial = w.serial
	if w.prev != nil {
		out.prev = &SelectedRef{w.prev.Slot, tell(w.prev.Certificate)}
	}
	return out
}

func (w *txnWorld) without(drop func(NormalRef, NormalRecord) bool) *txnWorld {
	for ref, r := range w.records {
		if drop(ref, r) {
			delete(w.records, ref)
			delete(w.frames, ref)
			delete(w.nodes, ref)
		}
	}
	return w
}

func byB(w *txnWorld) func(NormalRef, NormalRecord) bool {
	return func(_ NormalRef, r NormalRecord) bool { return r.Creator == w.a.OwnerPartner }
}

// Every rule of the typed graph refuses A's own chain by the same name when the word of B is
// only in B's RAM.
func TestReviewEveryRuleHoldsWithoutTheWordOfB(t *testing.T) {
	cases := append(append(txnOrderRuleCases(), txnSessionRuleCases()...), txnPhaseRuleCases()...)
	cases = append(append(cases, txnClauseRuleCases()...), txnAdoptionRuleCases()...)
	for _, c := range txnGraphCases() {
		cases = append(cases, txnRuleCase{c.name, c.want, func(t testing.TB, w *txnWorld) NormalRecovery {
			x := buildTxn(t, w, c.tweaks)
			if c.after != nil {
				return c.after(t, w, x, w.recovery())
			}
			return w.recovery()
		}})
	}
	skip := map[string]string{
		"cycle": "it is only in the declared nodes",
		"G-T2 same-stream ref to a later sequence": "the positions are given out again",
		"G-T1 two phase grants at one slot":        "the second grant has no exchange",
		"unprotected prepared":                     "a later grant proves the word that it drops",
		"kind 43 affinity copy unprotected":        "a later grant proves the word that it drops",
		"G-T10 lifetime cause unprotected":         "a later grant proves the word that it drops",
	}
	for _, c := range cases {
		if skip[c.name] != "" {
			continue
		}
		t.Run(c.name, func(t *testing.T) {
			w := newTxnWorld(t)
			c.build(t, w)
			own := asOwn(t, w)
			requireTxnDetail(t, VerifyTxnGraph(own.recovery(), own.frames), c.want)
			own.without(byB(own))
			requireTxnDetail(t, VerifyJournalTxnGraph(own.recovery(), own.frames), c.want)
		})
	}
}

func ownChain(t testing.TB) *txnWorld {
	w := newTxnWorld(t)
	buildTxn(t, w, nil)
	buildHomeAndLifetime(t, w)
	buildFloorAndClose(t, w)
	own := asOwn(t, w)
	if err := VerifyTxnGraph(own.recovery(), own.frames); err != nil {
		t.Fatalf("the whole chain: %v", err)
	}
	own.without(byB(own))
	if err := VerifyJournalTxnGraph(own.recovery(), own.frames); err != nil {
		t.Fatalf("the journals: %v", err)
	}
	return own
}

// refusedNamed wants a refusal whose text has want.
func refusedNamed(t *testing.T, name string, w *txnWorld, want string) {
	t.Helper()
	if err := VerifyJournalTxnGraph(w.recovery(), w.frames); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("%s: %v, want %q", name, err, want)
	}
}

func (w *txnWorld) copied() *txnWorld {
	return &txnWorld{a: w.a, o: w.o, hash: w.hash, prev: w.prev, serial: w.serial, seq: maps.Clone(w.seq), frames: maps.Clone(w.frames), records: maps.Clone(w.records), nodes: maps.Clone(w.nodes)}
}

// FINDING 1 (failed on 2757c6043). A later grant proves that B accepted A's result, so A's
// journal has that result: A synced it before B accepted. A graph with the grant and without
// the result is no journal of A. With the word of B the strict check wants the result, as
// what B's acceptance names; without it nothing does.
func TestReviewAnOwnResultBelowALaterGrantIsWanted(t *testing.T) {
	own := ownChain(t)
	for ref, r := range own.records {
		n, ok := r.Payload.(NormalResult)
		if !ok {
			continue
		}
		g, _ := grantOf(own.records[n.Grant])
		x := own.copied().without(func(y NormalRef, _ NormalRecord) bool { return y == ref })
		if err := VerifyJournalTxnGraph(x.recovery(), x.frames); (err == nil) != (g.Slot.Serial == own.serial) {
			t.Errorf("without A's result of slot %d of %d (kind %d): %v", g.Slot.Serial, own.serial, n.Grant.Kind, err)
		}
	}
}

// FINDING 2 (failed on 2757c6043). The order of the nodes is part of a recovery's canonical
// form. VerifyTxnGraph refuses another one, and this check must not mend it.
func TestReviewAnUnsortedGraphIsRefused(t *testing.T) {
	own := ownChain(t)
	r := own.recovery()
	slices.Reverse(r.Graph)
	if err := VerifyJournalTxnGraph(r, own.frames); err == nil {
		t.Error("a graph in no canonical order was taken")
	}
}

// Whatever is taken without the word of B is taken by the strict check once B's acceptances
// of the frames that are there are put back: the check adds nothing that B did not say.
func TestReviewNothingIsTakenThatBWouldNotComplete(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	w := newTxnWorld(t)
	buildTxn(t, w, nil)
	buildHomeAndLifetime(t, w)
	for _, whole := range []*txnWorld{w, asOwn(t, w)} {
		all := slices.SortedFunc(maps.Keys(whole.records), func(a, b NormalRef) int { return bytes.Compare(a.SHA256[:], b.SHA256[:]) })
		took := 0
		for range 120 {
			gone := map[NormalRef]bool{}
			for range rng.IntN(4) + 1 {
				gone[all[rng.IntN(len(all))]] = true
			}
			for ref, r := range whole.records {
				if r.Creator == whole.a.OwnerPartner && rng.IntN(3) > 0 {
					gone[ref] = true
				}
			}
			x := whole.copied()
			x.prev = nil // it may be gone
			x.without(func(y NormalRef, _ NormalRecord) bool { return gone[y] })
			if rng.IntN(2) == 0 { // and what depends on it
				for n := -1; n != len(x.records); {
					n = len(x.records)
					x.without(func(_ NormalRef, r NormalRecord) bool {
						return slices.ContainsFunc(normalDependencies(r.Payload), func(d NormalRef) bool {
							return whole.records[d].Creator != whole.a.OwnerPartner && x.nodes[d].Frame != d
						})
					})
				}
			}
			if VerifyJournalTxnGraph(x.recovery(), x.frames) != nil {
				continue
			}
			took++
			for n := -1; n != len(x.records); { // B's own words back
				n = len(x.records)
				for ref, r := range whole.records {
					if r.Creator == whole.a.OwnerPartner && !slices.ContainsFunc(normalDependencies(r.Payload), func(d NormalRef) bool { return x.nodes[d].Frame != d }) {
						x.records[ref], x.frames[ref], x.nodes[ref] = r, whole.frames[ref], whole.nodes[ref]
					}
				}
			}
			if err := VerifyTxnGraph(x.recovery(), x.frames); err != nil {
				t.Fatalf("taken without B, refused with it: %v", err)
			}
		}
		if took == 0 {
			t.Fatal("nothing was taken: the test shows nothing")
		}
	}
}

// Names of absent acceptances that no B can have given, and odd input: a refusal, no panic.
func TestReviewOddAbsentNames(t *testing.T) {
	for name, c := range map[string]struct {
		want string
		edit func(*txnWorld, *SlotSelection)
	}{
		"in another volume": {"grant/operation binding", func(_ *txnWorld, s *SlotSelection) { s.Acceptance.Stream.Volume = txnV2 }},
		// Every position of B's stream below its last one is that of another absent acceptance.
		"at the place of another absent one": {"set key", func(_ *txnWorld, s *SlotSelection) { s.Acceptance.Sequence-- }},
		"given by A to itself": {"incomplete", func(w *txnWorld, s *SlotSelection) {
			s.Acceptance.Stream, s.Acceptance.Creator = w.aStream(txnV1), w.a.Sequencer
		}},
	} {
		w := ownChain(t)
		w.without(func(_ NormalRef, r NormalRecord) bool {
			n, ok := r.Payload.(NormalResult)
			return ok && n.Selected == *w.prev
		})
		s := w.records[w.prev.Certificate].Payload.(SlotSelection)
		c.edit(w, &s)
		w.again(t, w.prev.Certificate, s)
		refusedNamed(t, name, w, c.want)
	}

	w := ownChain(t)
	w.a.OwnerPartner = Launch{w.a.OwnerPartner.Node, fixtureUUID(0x7e)}
	refusedNamed(t, "another launch of B in the authority", w, "incomplete")
	for name, r := range map[string]NormalRecovery{"zero": {}, "without its authority": {Graph: w.recovery().Graph}} {
		if err := VerifyJournalTxnGraph(r, w.frames); err == nil {
			t.Errorf("a recovery %s was taken", name)
		}
	}
	for ref := range w.frames {
		w.frames[ref] = nil
	}
	refusedNamed(t, "frames without bytes", w, "envelope")
}

// The bound of the graph counts the absent acceptances too, two for each slot of A's own.
// 586 slots have 2930 frames in the journals, and are the first that are too many.
func TestReviewTheBoundCountsWhatIsAbsent(t *testing.T) {
	id := func(kind byte, i int) UUID {
		return UUID{kind, byte(i >> 8), byte(i), 1, 1, 1, 0x41, 1, 0x81, 1}
	}
	w := newTxnWorld(t)
	for i := range 586 {
		w.phase(t, txnV1, id(0xe1, i), func(h TxnSlot) any {
			return TxnSession{Header: h, Principal: Principal{Realm: fixtureUUID(0x11), Subject: "u"}, Anchor: txnV1, Nonce: id(0xe2, i), State: TxnSessionOpen, Credentials: Credentials{UID: 1, GID: 1}}
		})
	}
	own := asOwn(t, w)
	own.without(byB(own))
	refusedNamed(t, "586 slots", own, "array count")
	last := own.records[own.prev.Certificate].Payload.(SlotSelection)
	own.prev, own.serial = last.Predecessor, own.serial-1
	grant := bytes.Clone(own.frames[last.Grant])
	own.without(func(ref NormalRef, r NormalRecord) bool {
		c, isChoice := r.Payload.(OriginChoice)
		n, isResult := r.Payload.(NormalResult)
		f, isFragment := r.Payload.(OriginFragment)
		s, isSelection := r.Payload.(SlotSelection)
		return ref == last.Grant || isChoice && c.Grant == last.Grant || isResult && n.Grant == last.Grant || isSelection && s.Grant == last.Grant ||
			isFragment && bytes.Equal(f.GrantBytes, grant)
	})
	if err := VerifyJournalTxnGraph(own.recovery(), own.frames); err != nil {
		t.Errorf("585 slots: %v", err)
	}
}
