package origintxn

import (
	"bytes"
	"errors"
	"math/rand/v2"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// Last look at ad5-origintxn, d3469265 (REVIEW-ad5-origintxn.md on ad5-review-origintxn).

// The comparison of the old history, and both ends of a wait, over honest histories: four authorities
// one after the other, each ended at a random step by a crash of A, of B, of both or of W, or by a planned
// change. From a random one on, C is dead and fenced. What A and B had synced of their own frames is
// drawn once for each authority. Every recovery decides, and keeps every answer.
//
// Then the end of W's journal is lost, at random depths. If a commit that was answered is gone without
// an error, no disk that is left names a lost frame or its selection.
func TestReviewF2HonestHistoriesOverManyAuthorities(t *testing.T) {
	t.Parallel()
	const histories, authorities = 24, 4
	open, fenced, silent, refused, kept := 0, 0, 0, 0, 0
	for seed := range uint64(histories) {
		rng := rand.New(rand.NewPCG(seed, 9))
		w := newSyncWorld(scenarios[seed%2].begin(t))
		dies := 1 + rng.IntN(2*authorities-2) // or never
		fence := record.Hash{0xfe, byte(seed)}
		behind := map[uint64]int{}
		number := uint64(3)
		synced := func(ref record.NormalRef) bool { return w.made[ref] <= behind[ref.Stream.Epoch] }
		var in RecoverInput
		for n := 1; n <= authorities; n++ {
			for range 5 + rng.IntN(150) {
				if !w.go1() {
					break
				}
			}
			if w.seq.cur != nil {
				open++
			}
			next := w.next(w.la, w.lb)
			switch event := rng.IntN(5); {
			case n < dies && dies <= authorities && (event == 0 || event == 2): // else C's journal is on its disk alone
			case n == dies: // planned, so that C's journal is in A's copy
				w.gone[w.lc.Node] = true
				next.FenceLineage = append(slices.Clone(next.FenceLineage), fence)
			case event == 0:
				w.crash(w.la)
			case event == 1:
				w.crash(w.lb)
			case event == 2:
				w.crash(w.la)
				w.crash(w.lb)
			case event == 3:
				w.crash(w.lw)
			}
			next.Sequencer, next.OwnerPartner = w.la, w.lb
			behind[w.a.Volumes[0].Epoch] = w.step - rng.IntN(40)
			w.seal()
			for i, e := range w.equiv {
				if e.Missing == w.lc.Node && len(e.Frames) == 0 && n > dies && e.Fence == (record.Hash{}) {
					w.equiv[i].Fence = fence
				}
			}
			in = w.evidence(w.input(next), synced)
			r, err := Recover(in)
			if err != nil {
				t.Fatalf("history %d, authority %d, C dead from %d on: %v", seed, n, dies, err)
			}
			if err := w.kept(r); err != nil {
				t.Fatalf("history %d, authority %d: %v", seed, n, err)
			}
			if n > dies {
				fenced++
			}
			if n == authorities {
				break
			}
			if err := w.install(next, r); err != nil {
				t.Fatal(err)
			}
			// A barrier message of the old authority, to the same launch of A: the harness takes its refusal for a fault.
			w.queue = slices.DeleteFunc(w.queue, func(m Message) bool { return m.Kind == MsgDomain })
			number++
			last := number
			w.then = func() { w.submit([]record.Launch{w.lw, w.la}[last%2], last) }
			w.note()
		}
		whole := journalOf(t, in, w.lw.Node).Frames
		for range 6 {
			if len(whole) == 0 {
				break
			}
			lost := 1 + rng.IntN(len(whole))
			cut := in
			cut.Journals = slices.Clone(in.Journals)
			journalOf(t, cut, w.lw.Node).Frames = whole[:len(whole)-lost]
			cut = w.evidence(cut, synced)
			r, err := Recover(cut)
			if err != nil {
				refused++
				continue
			}
			missing := false
			for rid, reply := range w.told {
				missing = missing || reply.State == Committed && !hasCommit(r, rid)
			}
			if !missing {
				kept++
				continue
			}
			silent++
			gone := map[record.NormalRef]bool{}
			for _, raw := range whole[len(whole)-lost:] {
				gone[w.decoded(raw).ref] = true
			}
			for _, raw := range w.async {
				if p, ok := w.decoded(raw).rec.Payload.(record.SlotSelection); ok && gone[p.Choice] {
					gone[w.decoded(raw).ref] = true
				}
			}
			for _, j := range cut.Journals {
				for _, raw := range w.disk(j.Node, j.Frames, synced) {
					for ref := range gone {
						if bytes.Contains(raw, ref.SHA256[:]) {
							t.Fatalf("history %d, %d frames lost: silent, and the disk of %x names a lost frame of kind %d", seed, lost, j.Node[:1], ref.Kind)
						}
					}
				}
			}
		}
	}
	t.Logf("%d honest recoveries, %d ends with an open slot, %d with C fenced; W's end lost: %d refused, %d keep every commit, %d silent without a trace", histories*authorities, open, fenced, refused, kept, silent)
	if open == 0 || fenced == 0 {
		t.Fatal("the histories do not reach both")
	}
}

// answerLost is finding 5. A client has the answer COMMITTED for rid. W's disk loses its end, back to
// the decision; C's disk names a lost frame, and is gone as well. A and B end, and A's disk has the
// grant of the decision as its last one. With C's disk that is a contradiction, and without it it
// waits, since that disk may have the only statement. The result has an empty copy for C, last.
func (w *syncWorld) answerLost(rid record.RequestID) RecoverInput {
	t := w.t
	t.Helper()
	hash, err := record.NormalAuthorityHash(w.a)
	if err != nil {
		t.Fatal(err)
	}
	// The grant of rid's decision, and W's journal up to it.
	var decision grant
	for ref, raw := range w.async {
		if grantKind(ref.Kind) {
			g := w.granted(raw)
			if p, ok := g.rec.Payload.(record.TxnDecision); ok && p.ID.Request == rid {
				decision = g
			}
		}
	}
	holder := w.la
	w.crash(w.la)
	w.crash(w.lb)
	in := w.input(w.next(w.la, w.lb))
	log := journalOf(t, in, w.lw.Node)
	at := slices.IndexFunc(log.Frames, func(raw []byte) bool {
		p, ok := w.decoded(raw).rec.Payload.(record.OriginFragment)
		return ok && bytes.Equal(p.GrantBytes, decision.raw)
	})
	if at < 0 {
		t.Fatal("no decision")
	}
	lost := w.decoded(log.Frames[at+1]).ref // the choice
	log.Frames = log.Frames[:at]
	in = w.evidence(in, func(ref record.NormalRef) bool { return w.made[ref] <= w.made[decision.ref] })
	c := slices.IndexFunc(in.Witnesses, func(x Witness) bool { return x.Authority == hash && x.Disk.Node == w.lc.Node })
	in.Witnesses[c].Disk.Statements = append(in.Witnesses[c].Disk.Statements, selection.Statement{Stream: lost.Stream, Through: lost.Sequence, Frame: &lost})
	if _, err := Recover(in); !errors.Is(err, ErrContradiction) {
		t.Fatalf("with C's disk: %v", err)
	}
	in.Witnesses = slices.DeleteFunc(slices.Clone(in.Witnesses), func(x Witness) bool { return x.Disk.Node == w.lc.Node })
	in.Journals = slices.DeleteFunc(slices.Clone(in.Journals), func(j Journal) bool { return j.Node == w.lc.Node })
	in.Equivalents = append(slices.Clone(in.Equivalents), Equivalent{Authority: hash, Holder: holder, Missing: w.lc.Node})
	if _, err := Recover(in); !errors.Is(err, ErrWaiting) {
		t.Fatalf("without C's disk: %v", err)
	}
	return in
}

// answer drives request number, through W, to its answer.
func (w *syncWorld) answer(number uint64) record.RequestID {
	w.t.Helper()
	rid := record.RequestID{Session: w.session, Number: number}
	w.then = func() { w.submit(w.lw, number) }
	for w.told[rid].State != Committed {
		if !w.go1() {
			w.t.Fatalf("request %d has no answer", number)
		}
	}
	return rid
}

// Finding 5. C was fenced once, came back with a new launch, and is alive under a later authority, whose
// lineage has that fence for good (each successor inherits it). Under the present one it did nothing.
// Whatever shows that it came back refutes the old fence: recovery waits, as without one. Before the
// cure the answered commit was gone without an error.
func TestReviewF2AnOldFenceOfANodeThatCameBackIsRefused(t *testing.T) {
	t.Parallel()
	for name, alive := range map[string]func(*syncWorld){
		"C chose under an earlier authority": func(w *syncWorld) {
			w.submit(w.lc, 4)
			w.end()
		},
		"C was the partner of an earlier authority": func(w *syncWorld) {
			w.successor(w.evidence(w.input(w.next(w.la, w.lc)), all))
			w.end()
		},
	} {
		w := newSyncWorld(scenarios[0].begin(t))
		w.end()
		alive(w)
		w.successor(w.evidence(w.input(w.next(w.la, w.lb)), all))
		w.end()
		in := w.answerLost(w.answer(5))
		in.Equivalents[len(in.Equivalents)-1].Fence = w.a.FenceLineage[0]
		if _, err := Recover(in); !errors.Is(err, ErrWaiting) {
			t.Errorf("%s: %v, want waiting", name, err)
		}
	}
}

// The limit of that. C is alive, but nothing that is left shows it: only its own lost disk did. That no
// launch of C was admitted after the fence is then the caller's word alone, and a false one loses
// the answered commit without an error. Whoever fills in Fence has to compare the launch in the
// record of the fence with the latest launch of the node. If this test fails, the code has learnt to see it.
func TestReviewF2AnOldFenceWithoutATraceIsTheCallersWord(t *testing.T) {
	t.Parallel()
	w, rid, _ := answered(t, 0)
	in := w.answerLost(rid)
	in.Equivalents[len(in.Equivalents)-1].Fence = w.a.FenceLineage[0]
	r, err := Recover(in)
	if err != nil || hasCommit(r, rid) {
		t.Fatalf("no longer the caller's word alone; change the comment of Equivalent.Fence and the spec: %v", err)
	}
}

// Attack on the proof by a later authority: the kept copy of W for the first authority has lost its end, at each
// depth, and W's disk is gone. A's ledger still has the grants, so the last lost choice looks like
// an open slot, and the second authority has chosen grants. None of them rests on the shorter history.
func TestReviewF2ALaterGrantDoesNotHideAShorterCopy(t *testing.T) {
	t.Parallel()
	w, rid, _ := answered(t, 0)
	w.crash(w.lb)
	w.successor(w.evidence(w.input(w.next(w.la, w.lb)), all))
	w.end()
	in := w.input(w.next(w.la, w.lb))
	in.Journals = slices.DeleteFunc(slices.Clone(in.Journals), func(j Journal) bool { return j.Node == w.lw.Node })
	if r, err := Recover(w.evidence(in, all)); err != nil || !hasCommit(r, rid) {
		t.Fatalf("nothing lost: %v", err)
	}
	first, _ := record.NormalAuthorityHash(w.lineage[0])
	at := slices.IndexFunc(in.Equivalents, func(e Equivalent) bool { return e.Authority == first && e.Missing == w.lw.Node })
	copies := slices.Clone(in.Equivalents)
	var own [][]byte
	for _, raw := range copies[at].Frames {
		if w.decoded(raw).ref.Stream.Origin == w.lw.Node {
			own = append(own, raw)
		}
	}
	slot := func(raw []byte) uint64 {
		switch p := w.decoded(raw).rec.Payload.(type) {
		case record.OriginFragment:
			return w.granted(p.GrantBytes).header.Slot.Serial
		case record.OriginChoice:
			return p.Slot.Serial
		case record.NormalResult:
			return p.Selected.Slot.Serial
		}
		return 0
	}
	slices.SortFunc(own, func(p, q []byte) int { return int(slot(p)) - int(slot(q)) })
	last, refused, open := slot(own[len(own)-1]), 0, 0
	for keep := uint64(0); keep < last; keep++ {
		// A's ledger ends with the first lost grant, or it is whole.
		for _, whole := range []bool{false, true} {
			cut := in
			cut.Equivalents = slices.Clone(copies)
			cut.Equivalents[at].Frames = slices.DeleteFunc(slices.Clone(own), func(raw []byte) bool { return slot(raw) > keep })
			end := 0
			for ref, raw := range w.async {
				if grantKind(ref.Kind) && ref.Stream.Epoch == 7 && w.granted(raw).header.Slot.Serial == keep+1 {
					end = w.made[ref]
				}
			}
			r, err := Recover(w.evidence(cut, func(ref record.NormalRef) bool {
				return whole || ref.Stream.Epoch != 7 || w.made[ref] <= end
			}))
			if err == nil {
				t.Fatalf("slots after %d of %d lost, ledger whole %v: no error, commit there %v", keep, last, whole, hasCommit(r, rid))
			}
			if refused++; errors.Is(err, ErrWaiting) {
				open++
			}
		}
	}
	t.Logf("%d shorter copies refused, %d of them wait", refused, open)
}
