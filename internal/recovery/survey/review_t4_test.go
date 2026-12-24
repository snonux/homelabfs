package survey

import (
	"reflect"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// Attacks of the independent review of ad5 T4. The tests named ...Shows... pass today and
// describe a gap: whoever closes it turns the last comparison round.

func sealAll(t *testing.T, h *history, change func(all []Disk)) []Report {
	t.Helper()
	var all []Disk
	for n := range nodes {
		all = append(all, h.disk(n))
	}
	if change != nil {
		change(all)
	}
	var out []Report
	for _, d := range all {
		r, err := Seal(h.auth, h.promise(), d)
		if err != nil {
			t.Fatal(err)
		}
		if r.Disk.Unread != "" {
			t.Fatalf("not read: %s", r.Disk.Unread)
		}
		out = append(out, r)
	}
	return out
}

func absent(d selection.Decision) bool {
	return slices.ContainsFunc(d.Cut, func(s selection.Slot) bool { return s.Basis == selection.BasisClosedAbsence })
}

// answered is one acknowledged write through C whose selection was in A's memory only. A
// has the grant on its disk, and that names C's journal.
func answered(t *testing.T) *history {
	h := newHistory(t, 1)
	h.write(nC, true, 5)
	h.nodes[nA].synced = 1
	for n := range h.nodes {
		h.nodes[n].journal = h.nodes[n].journal[:h.nodes[n].synced]
	}
	return h
}

// F1. The reader of C's disk hands in no own journal and does not say so. The grant on A's
// disk names that journal, but the acknowledged write has no effect.
func TestReviewShowsAJournalThatWasNotHandedInCountsAsEmpty(t *testing.T) {
	h := answered(t)
	if d := decide(t, h.attempt(), sealAll(t, h, nil)); !d.Ready() || d.Cut[0].Outcome != selection.OutcomeCommit {
		t.Fatalf("the unedited evidence: %+v", d)
	}
	reports := sealAll(t, h, func(all []Disk) { all[nC].Journals = nil })
	if c := reports[nC].Records[0]; c.State != 2 || len(reports[nA].grants) != 1 || reports[nA].grants[0].Origin != launchOf(nC) {
		t.Fatalf("%+v", c)
	}
	if d := decide(t, h.attempt(), reports); !d.Ready() || !absent(d) {
		t.Fatalf("closed: %+v", d)
	}
}

// F2. C released the start of its journal after a checkpoint, as it may. What is left has
// all that is open, but other disks still name a frame that is gone.
func TestReviewShowsATrimmedJournalWaitsForEver(t *testing.T) {
	h := newHistory(t, 3)
	h.write(nC, true, 5)
	h.write(nC, true, 5)
	h.sync(nA)
	first := h.nodes[nC].journal[2].ref // the end of the first write
	h.put(nB, record.NormalFrontier{Stream: first.Stream, Received: first.Sequence, Durable: first.Sequence,
		Sources: []record.SourceCoverage{{Stream: first.Stream, Holder: launchOf(nB), Through: first.Sequence, Last: first}}}, frame{})
	h.sync(nB)
	h.crash()
	a := h.attempt()
	a.Base = 1
	if d := decide(t, a, sealAll(t, h, nil)); !d.Ready() || len(d.Cut) != 1 {
		t.Fatalf("whole: %+v", d.Blocks)
	}
	d := decide(t, a, sealAll(t, h, func(all []Disk) {
		for i, j := range all[nC].Journals {
			if j.Stream == streamOf(nC) {
				all[nC].Journals[i].Frames = j.Frames[3:]
			}
		}
	}))
	wantWait(t, d, selection.ReasonDoubtfulDisk)
}

// F3. A snapshot's floor is the first frame that has to stay. For a journal that has none
// yet, or that was released whole, that is the frame after the end. It says only that the
// frames before it were there.
func TestReviewAFloorAfterTheEndIsNoContradiction(t *testing.T) {
	h := newHistory(t, 4)
	h.write(nC, true, 5)
	h.sync(nA)
	b := record.SnapshotBarrier{Closure: uid(4), Set: uid(0x91), Phase: record.SnapshotRequested,
		Request: record.Hash{1}, Allowlist: record.Hash{2}, Plan: record.Hash{3}, Authority: h.hash, GateMS: 1, CutMS: 1, HoldMS: 1}
	requested, digest := h.put(nA, b, frame{}).ref, record.Hash{5}
	b.Phase, b.Previous, b.Checkpoint = record.SnapshotCutTaken, &requested, &digest
	b.Cuts = []record.NormalCut{{Volume: uid(0x11), Selected: *h.last}}
	b.Floors = []record.SnapshotFloor{{Stream: streamOf(nO), Floor: 1}}
	h.put(nA, b, frame{})
	h.sync(nA)
	h.crash()
	if d := decide(t, h.attempt(), sealAll(t, h, nil)); !d.Ready() {
		t.Fatalf("%+v", d.Blocks)
	}
}

// The first frame that has to stay, for each type that names one: the frames before it were
// there, so an end below them is still a contradiction.
func TestFirstFrameToStay(t *testing.T) {
	c, err := scopeOf(authority())
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []any{
		record.SnapshotFloor{Stream: streamOf(nO), Floor: 4},
		record.StreamStart{Stream: streamOf(nO), Start: 4},
		record.RetentionPin{Category: 1, Stream: streamOf(nO), From: 4},
	} {
		s := sayings{scope: c}
		s.walk(reflect.ValueOf(v))
		if s.unknown != nil || len(s.statements) != 1 || s.statements[0].Through != 3 {
			t.Errorf("%T: %+v %v", v, s.statements, s.unknown)
		}
	}
}

// F4. Every grant has its choice, so nothing rests on an absence. A mark at a node that
// chose nothing stops the closure all the same, and a repair does not take a mark away.
func TestReviewShowsAMarkStopsACutWithoutAnyAbsence(t *testing.T) {
	h := newHistory(t, 5)
	h.write(nO, true, 5)
	h.sync(nA)
	h.crash()
	if d := decide(t, h.attempt(), h.reports()); !d.Ready() || absent(d) {
		t.Fatalf("%+v", d)
	}
	h.nodes[nB].mark = "a copy was LOST and is repaired"
	wantWait(t, decide(t, h.attempt(), h.reports()), selection.ReasonDoubtfulDisk)
}

// F5. The same report arrives twice, also built again from the same disk: it counts once.
// Two that differ do not agree on one sealed disk.
func TestReviewARepeatedReportCountsOnce(t *testing.T) {
	h := staged(t)
	all := h.reports()
	want := decide(t, h.attempt(), all)
	got := decide(t, h.attempt(), append(slices.Clone(all), all[nC], h.reports()[nC]))
	if !want.Ready() || !reflect.DeepEqual(got, want) {
		t.Fatalf("twice: %+v\nonce: %+v", got, want)
	}
	other := h.disk(nC)
	other.Statements = []selection.Statement{{Stream: streamOf(nO), Through: 1}}
	r, err := Seal(h.auth, h.promise(), other)
	if err != nil {
		t.Fatal(err)
	}
	if d := decide(t, h.attempt(), append(all, r)); !d.Quarantined() {
		t.Fatalf("two different reports of one node: %+v", d)
	}
}

// The frontier needs the reports of both A and B. Behind an accepted equivalent for one of
// them no other check asks for its disk, though every slot has its choice.
func TestFrontierNeedsBothHolders(t *testing.T) {
	h := newHistory(t, 7)
	h.write(nO, true, 5)
	h.sync(nA)
	h.crash()
	for _, n := range []int{nA, nB, nC} {
		a := h.attempt()
		a.Excluded = []record.Launch{launchOf(n)}
		a.Equivalents = []selection.Equivalent{{Missing: launchOf(n), IssuedThrough: 1, Proof: selection.FrontierSurvey, Sources: h.reports()[n].sources}}
		d := decide(t, a, slices.Delete(h.reports(), n, n+1))
		if n == nC {
			if !d.Ready() {
				t.Fatalf("C is neither: %+v", d.Blocks)
			}
			continue
		}
		wantWait(t, d, selection.ReasonUnknownFrontier)
	}
}

// F6. B's disk is gone and has an accepted equivalent. O lives and says that it chose
// nothing, and no other node reports anything open. The slot has no way to end.
func TestReviewShowsAnEquivalentKeepsALivingOriginsSlotOpen(t *testing.T) {
	h := newHistory(t, 6)
	h.write(nO, true, 5)
	h.write(nO, true, 2)
	h.sync(nA)
	h.crash()
	a := h.attempt()
	a.Excluded = []record.Launch{launchOf(nC)}
	a.Equivalents = []selection.Equivalent{{Missing: launchOf(nC), IssuedThrough: 2, Proof: selection.FrontierSurvey}}
	d := decide(t, a, slices.Delete(h.reports(), nC, nC+1))
	wantWait(t, d, selection.ReasonUnknownChoice)
}

// Random histories with one disk gone behind an equivalent, and perhaps the end of another
// one lost: no slot is ever absent then, and no acknowledged write that is still shown is
// lost.
func TestReviewNoAbsenceBehindAnEquivalent(t *testing.T) {
	ready, blocked := 0, 0
	for seed := range uint64(600) {
		h := newHistory(t, seed)
		h.run()
		h.crash()
		out := h.r.IntN(nodes)
		h.nodes[out] = node{}
		if h.r.IntN(2) == 0 {
			h.loseEnd((out+1+h.r.IntN(nodes-1))%nodes, h.r.IntN(2) == 0, h.r.IntN(2) == 0)
		}
		h.judge()
		a := h.attempt()
		a.Excluded = []record.Launch{launchOf(out)}
		a.Equivalents = []selection.Equivalent{{Missing: launchOf(out), IssuedThrough: uint64(len(h.writes)), Proof: selection.FrontierSurvey}}
		d := decide(t, a, slices.Delete(sealAll(t, h, nil), out, out+1))
		if absent(d) {
			t.Fatalf("seed %d: absent behind an equivalent: %+v", seed, d)
		}
		if why := h.lost(d); why != "" {
			t.Fatalf("seed %d: %s", seed, why)
		}
		if d.Ready() {
			ready++
		} else {
			blocked++
		}
	}
	if ready == 0 || blocked == 0 {
		t.Fatalf("ready %d, blocked %d: the histories show nothing", ready, blocked)
	}
	t.Logf("ready %d, blocked %d", ready, blocked)
}

// Without any loss, a restart of all nodes decides. Copies and checkpoints that overtake
// A's or B's own sync are no contradiction.
func TestReviewOrdinaryRestartDecides(t *testing.T) {
	for seed := range uint64(600) {
		h := newHistory(t, seed+100000)
		h.run()
		h.crash()
		h.judge()
		d := decide(t, h.attempt(), sealAll(t, h, nil))
		if !d.Ready() {
			t.Fatalf("seed %d waits: %+v", seed, d.Blocks)
		}
		if why := h.lost(d); why != "" {
			t.Fatalf("seed %d: %s", seed, why)
		}
	}
}
