package normalnode

import (
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of the cures of O1, O2 and O3 (r15-one-order-5b0, b7149dbf), my own attacks on the
// kept place (Equivalent.EndsAt). Report: REVIEW-r15-5b0.md on r15-review-5b0. A test that
// shows a finding logs it and says "cured" once it no longer occurs.

// look5b0Places are the records of a place among kept, and the rest.
func look5b0Places(kept []origintxn.Equivalent) (places, copies []origintxn.Equivalent) {
	for _, e := range kept {
		if e.EndsAt != nil {
			places = append(places, e)
		} else {
			copies = append(copies, e)
		}
	}
	return places, copies
}

// look5b0With is in with more kept things handed in.
func look5b0With(in origintxn.RecoverInput, kept ...origintxn.Equivalent) origintxn.RecoverInput {
	in.Equivalents = append(slices.Clone(in.Equivalents), kept...)
	return in
}

// look5b0Alone is a history in which C chose COMMIT and A has no certificate of it: A's
// power is cut at the first sync behind C's request at which a recovery over every disk
// reads the COMMIT and keeps a copy of C's journal. It returns the evidence, C's node and
// what that recovery kept.
func look5b0Alone(t *testing.T, seed uint64) (w *powerWorld, in origintxn.RecoverInput, c record.UUID, kept []origintxn.Equivalent) {
	t.Helper()
	for at := 1; ; at++ {
		w = newPowerWorld(t, seed, vfs.Lose)
		if !w.begin() || !w.work(1) {
			t.Fatal("dark")
		}
		p := w.power[roleA]
		p.mu.Lock()
		p.at = p.syncs + at
		p.mu.Unlock()
		w.asksOfC("three")
		cut := w.dark()
		w.net.lose.set(nil)
		w.cut(true)
		in, c = w.othersInput(true), w.nodes[roleC].launch.Node
		if first, err := origintxn.Recover(in); err == nil && len(first.OthersWrites()) == 1 && first.OthersWrites()[0].Commit {
			if _, copies := look5b0Places(first.Volatile()); slices.ContainsFunc(copies, func(e origintxn.Equivalent) bool { return e.Missing == c && len(e.Frames) > 0 }) {
				return w, in, c, first.Volatile()
			}
		}
		if !cut {
			t.Fatal("no cut left a choice of C without a certificate of A")
		}
	}
}

// What a recovery keeps is more than one record: a place for each other node, and a copy
// of C's journal. They are written one after the other, so a power cut leaves a part of
// them. The first recovery read a COMMIT of C from C's journal alone; behind it C's disk
// comes back without the choice. With each part of what was kept, the later recovery:
//
//   - never reads no write, which the test asks;
//   - with the copy alone, or with everything, reads the COMMIT;
//   - with the places and without the copy waits, for ever if C's choice is gone (W1): the
//     place says that a recovery ended there, though nothing proves that its successor
//     ever served. Before the cure this evidence was read as no write.
//
// So whoever writes what is kept (5b) must write the copies first and the places last.
func TestLook5b0APartOfWhatWasKept(t *testing.T) {
	w, in, c, kept := look5b0Alone(t, 571)
	places, copies := look5b0Places(kept)
	if len(places) < 2 || len(copies) == 0 {
		t.Fatalf("the first recovery kept %d places and %d copies", len(places), len(copies))
	}
	lost, ok := w.withoutCsChoice()
	if !ok {
		t.Fatal("C's journal has no choice")
	}
	one := slices.DeleteFunc(slices.Clone(places), func(e origintxn.Equivalent) bool { return e.Missing == c })
	for _, x := range []struct {
		name string
		kept []origintxn.Equivalent
		want string // "" for a wait or a refusal
	}{
		{"everything", kept, "COMMIT"},
		{"the copy alone", copies, "COMMIT"},
		{"the copy and the place of one node", append(slices.Clone(copies), one...), "COMMIT"},
		{"the places alone", places, ""},
		{"the place of one node alone", one, ""},
	} {
		got, err := look5aRead(look5b0With(lost, x.kept...))
		switch {
		case got == "nothing" || got == "DECLINE":
			t.Fatalf("with %s kept, and C's disk without its choice: the recovery reads %s behind a COMMIT", x.name, got)
		case x.want != "" && got != x.want:
			t.Fatalf("with %s kept: %s (%v)", x.name, got, err)
		case x.want == "" && errors.Is(err, origintxn.ErrWaiting):
			t.Logf("W1: with %s kept and without the copy, C's disk without its choice: the recovery waits: %v", x.name, err)
		default:
			t.Logf("with %s kept: %s (%v)", x.name, got, err)
		}
	}
	// With C's disk as it is, a part of what was kept changes nothing.
	for name, part := range map[string][]origintxn.Equivalent{"the places alone": places, "the copy alone": copies, "nothing": nil} {
		if got, err := look5aRead(look5b0With(in, part...)); got != "COMMIT" {
			t.Fatalf("every disk as it is, with %s kept: %s (%v)", name, got, err)
		}
	}
}

// A kept place that is older or newer than the disks. The place is moved by hand, as a
// record of another recovery would be. One that is behind the last slot of the disks makes
// the recovery wait (a disk is older than then). One that is before a choice of C without a
// certificate makes that choice decide nothing: the write is read as none, as the recovery
// that kept the place read it. One that is before a certified write does not go on; by
// which name is logged (N1). Two places that differ: the lower one stands, whatever the
// order.
func TestLook5b0AKeptPlaceThatDoesNotFitTheDisks(t *testing.T) {
	_, in, _, kept := look5b0Alone(t, 572)
	places, _ := look5b0Places(kept)
	at := *places[0].EndsAt
	moved := func(to uint64, of []origintxn.Equivalent) []origintxn.Equivalent {
		out := slices.Clone(of)
		for i := range out {
			out[i].EndsAt = &to
		}
		return out
	}
	if got, err := look5aRead(look5b0With(in, moved(at+1, places)...)); got != "waits" {
		t.Fatalf("a place behind the disks' last slot: %s (%v)", got, err)
	}
	before, err := look5aRead(look5b0With(in, moved(at-1, places)...))
	if before == "COMMIT" {
		t.Fatalf("a place before C's choice, and the choice decides: %v", err)
	}
	t.Logf("a place before C's choice without a certificate: %s (%v)", before, err)
	for _, order := range [][]origintxn.Equivalent{
		append(moved(at-1, places[:1]), places[1:]...),
		append(slices.Clone(places[1:]), moved(at-1, places[:1])...),
	} {
		if got, err := look5aRead(look5b0With(in, order...)); got != before {
			t.Fatalf("two places, %d and %d: %s (%v), and with the lower one alone %s", at-1, at, got, err, before)
		}
	}

	w := answeredOfC(t, 573)
	whole := w.othersInput(true)
	first, err := origintxn.Recover(whole)
	if err != nil {
		t.Fatal(err)
	}
	certified, _ := look5b0Places(first.Volatile())
	got, err := look5aRead(look5b0With(whole, moved(*certified[0].EndsAt-1, certified)...))
	switch {
	case got != "refused" && got != "waits":
		t.Fatalf("a place before a certified write: %s (%v)", got, err)
	case errors.Is(err, origintxn.ErrContradiction):
		t.Logf("N1 is cured: a place before a certified write is the contradiction that the text names: %v", err)
	default:
		t.Logf("N1: a place before a certified write is no contradiction by name: an older check answers first: %s (%v)", got, err)
	}
}

// look5b0Moment is in as the closure was before its first phase slot: each node's journal
// and sealed disk end before its first frame of one, and no disk names more of A's stream.
func look5b0Moment(t *testing.T, w *powerWorld, in origintxn.RecoverInput) origintxn.RecoverInput {
	t.Helper()
	phase := func(r record.NormalRecord) bool {
		_, is := phaseSlot(r.Payload)
		return is
	}
	a := w.nodes[roleA].launch.Node
	_, aSequence := firstFrameOf(t, in, a, phase)
	if aSequence == 0 {
		t.Fatal("A's journal has no phase slot")
	}
	out := in
	for _, role := range []int{roleA, roleB, roleC} {
		node := w.nodes[role].launch.Node
		index, sequence := firstFrameOf(t, in, node, phase)
		if index < 0 {
			i := slices.IndexFunc(in.Journals, func(j origintxn.Journal) bool { return j.Node == node })
			if i < 0 {
				continue
			}
			index, sequence = len(in.Journals[i].Frames), ^uint64(0)
		}
		out = olderDisk(out, node, a, index, sequence, aSequence)
	}
	return out
}

// What lies behind a kept place that is no ordinary write of another origin. C's write is
// answered, then a session and a transaction run. The first recovery is given every disk
// in the state before the first phase slot, which reads like the closure at that moment
// (the author's open point): it reads C's write, no transaction, and keeps its place. The
// later recovery gets every disk as it is, and what the first kept. The rule of the place
// speaks of ordinary grants to other origins alone. If the later recovery goes on and reads
// the transactions behind the place, two successors in turn begin from other histories
// (P1). The test logs what it reads.
func TestLook5b0BehindAKeptPlaceThereAreRuns(t *testing.T) {
	w := newPowerWorld(t, 574, vfs.Lose)
	if !w.begin() {
		t.Fatal("dark")
	}
	if _, effect := w.toldC(w.asksOfC("three")); !effect {
		t.Fatal("C's client was not answered")
	}
	if !w.work(1) {
		t.Fatal("no transaction behind C's write")
	}
	w.cut(true)
	in := w.othersInput(true)
	whole, err := origintxn.Recover(in)
	if err != nil || len(whole.OthersWrites()) != 1 || len(whole.Transactions()) == 0 {
		t.Fatalf("every disk as it is: %v", err)
	}
	first, err := origintxn.Recover(look5b0Moment(t, w, in))
	if err != nil {
		t.Logf("the earlier moment is not read: %v", err)
		return
	}
	if len(first.OthersWrites()) != 1 || len(first.Transactions()) != 0 || len(first.Sessions()) != 0 {
		t.Fatalf("the earlier moment reads %d writes, %d transactions, %d sessions", len(first.OthersWrites()), len(first.Transactions()), len(first.Sessions()))
	}
	places, _ := look5b0Places(first.Volatile())
	if len(places) == 0 {
		t.Fatal("the first recovery kept no place")
	}
	later, err := origintxn.Recover(look5b0With(in, first.Volatile()...))
	switch {
	case err != nil:
		t.Logf("P1 is cured: behind a place at serial %d the later recovery does not go on over the runs behind it: %v", *places[0].EndsAt, err)
	case later.Baseline() == first.Baseline():
		t.Log("P1 is cured: the later recovery reads the first one's history")
	default:
		t.Logf("P1: the first recovery ended the authority at serial %d with no session and no transaction; the later one, with that place handed in, reads %d sessions and %d transactions behind it and another history, with no error",
			*places[0].EndsAt, len(later.Sessions()), len(later.Transactions()))
	}
}

// The place stands for no disk, the text says. The node's reading of a sealed disk has a
// spot that asks whether a copy for the node came in (run_recovery.go, the mark of a cut
// end): there every kept thing for the node counts, a place too. C's power is cut at each
// of its syncs on a disk that tears; the mark of doubt on C's sealed disk is compared with
// and without a place handed in. A mark that a place takes away is logged (M1).
func TestLook5b0APlaceAndTheMarkOfACutEnd(t *testing.T) {
	taken, marked := 0, 0
	for at := 1; ; at++ {
		w := newPowerWorld(t, 575, vfs.Tear)
		if !w.begin() {
			t.Fatal("dark")
		}
		p := w.power[roleC]
		p.mu.Lock()
		p.at = p.syncs + at
		p.mu.Unlock()
		w.asksOfC("three")
		cut := w.dark()
		w.net.lose.set(nil)
		w.cut(true)
		c := w.nodes[roleC].launch.Node
		mark := func() string {
			for _, wt := range w.othersInput(true).Witnesses {
				if wt.Disk.Node == c {
					return wt.Disk.Mark
				}
			}
			return ""
		}
		without := mark()
		old := w.lineage[len(w.lineage)-1]
		hash, err := record.NormalAuthorityHash(old)
		if err != nil {
			t.Fatal(err)
		}
		zero := uint64(0)
		w.kept = append(w.kept, origintxn.Equivalent{Authority: hash, Holder: old.Sequencer, Missing: c, EndsAt: &zero})
		with := mark()
		if without != "" {
			marked++
			if with == "" {
				taken++
			}
		}
		if !cut {
			break
		}
	}
	if marked == 0 {
		t.Log("no cut of C left a mark on its sealed disk; M1 rests on reading")
		return
	}
	if taken == 0 {
		t.Logf("M1 is cured: at %d cuts C's disk has a mark of a cut end, and a place takes none away", marked)
		return
	}
	t.Logf("M1: at %d of %d cuts with a mark of a cut end on C's sealed disk, a record of a place for C takes the mark away", taken, marked)
}
