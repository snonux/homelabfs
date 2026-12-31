package normalnode

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The recovery reads a chosen ordinary write of another origin (r15 slice 5a, first step;
// docs/spec/Transactions/10-one-order-mixed-chain.md, item 2). O is C, and its memory
// holder is A. Real disks; the power of A, or of A and B, is cut behind the write.

// othersInput is the evidence of a recovery by A's roles over the world's disks, with the
// reading of the others' writes as asked.
func (w *powerWorld) othersInput(read bool) origintxn.RecoverInput {
	w.t.Helper()
	w.lineage = append(w.lineage, w.authority)
	defer func() { w.lineage = w.lineage[:len(w.lineage)-1] }()
	e, err := w.evidence(w.t.Context(), w.authority)
	if err != nil {
		w.t.Fatal(err)
	}
	a := w.nodes[roleA].r.roles
	a.cfg.runs.othersWrites = read
	defer func() { a.cfg.runs.othersWrites = false }()
	_, _, baseline, err := a.captured(w.t.Context(), e.Predecessors[0])
	if err != nil {
		w.t.Fatal(err)
	}
	in, _, _, err := a.runInput(w.t.Context(), a.cfg.Journals.(*SharedJournals).limits, w.authority, e, baseline, nil)
	if err != nil {
		w.t.Fatal(err)
	}
	return in
}

// A write of C that went its whole way is read by its choice in C's journal, with A's power
// cut alone and with B's too: one write, of C's launch, a COMMIT with the grant's redo.
// Without the reading it is refused by the old name.
func TestTheRecoveryReadsAWriteOfAnotherOrigin(t *testing.T) {
	for _, both := range []bool{false, true} {
		w := newPowerWorld(t, 501, vfs.Lose)
		if !w.begin() {
			t.Fatal("dark")
		}
		c := w.nodes[roleC].launch
		w.create("three")
		if !strings.Contains(w.names(), "three") {
			t.Fatalf("C's write is not shown: %q", w.names())
		}
		w.cut(both)
		if _, err := origintxn.Recover(w.othersInput(false)); !errors.Is(err, origintxn.ErrUnsupported) || !strings.Contains(err.Error(), "ordinary operation") {
			t.Fatalf("both %v, without the reading: %v", both, err)
		}
		r, err := origintxn.Recover(w.othersInput(true))
		if err != nil {
			t.Fatalf("both %v: %v", both, err)
		}
		got := r.OthersWrites()
		if len(got) != 1 || got[0].Origin != c || !got[0].Commit || got[0].Volume != w.authority.Volumes[0].Volume || got[0].Serial == 0 {
			t.Fatalf("both %v: the recovery read %+v", both, got)
		}
		// The write is an effect of the view since slice 5b (before, the effects had none).
		if effects := r.Effects(); len(r.OwnWrites()) != 0 || len(effects) != 1 || effects[0].Other == nil || effects[0].Other.Operation != got[0].Operation {
			t.Fatalf("both %v: own writes %d, effects %+v", both, len(r.OwnWrites()), effects)
		}
	}
}

// With the reading on, a successor begins over a history with a write of another origin and
// shows the write. With it off, as in every daemon, the install is refused and the node has
// no authority. (Until slice 5b this was TestNoSuccessorBeginsOverAnothersWriteYet: no view
// applied such writes, and the history's builder refused it by a name of its own,
// fsservice.ErrOthersWritesRead, which is gone with its reason.)
func TestASuccessorBeginsOverAnothersWriteOnlyWithTheReading(t *testing.T) {
	w := newPowerWorld(t, 502, vfs.Lose)
	if !w.begin() {
		t.Fatal("dark")
	}
	w.create("three")
	w.cut(true)
	w.lineage = append(w.lineage, w.authority)
	err := w.nodes[roleA].r.Install(w.authority)
	if !errors.Is(err, origintxn.ErrUnsupported) || !strings.Contains(err.Error(), "ordinary operation") || w.nodes[roleA].r.Installed() {
		t.Fatalf("without the reading: %v, installed %v", err, w.nodes[roleA].r.Installed())
	}
	for _, n := range w.nodes {
		n.r.roles.cfg.runs.othersWrites = true
	}
	if err := w.nodes[roleA].r.Install(w.authority); err != nil || !w.nodes[roleA].r.Installed() {
		t.Fatalf("with the reading: %v", err)
	}
	if !w.shows("three") {
		t.Fatal("the successor does not show the write of the other origin")
	}
}

// asksOfC sends a create of C to A and returns its operation. Unlike create it does not
// end the test if A is dark.
func (w *powerWorld) asksOfC(name string) record.UUID { return w.asksOf(roleC, name) }

func (w *powerWorld) asksOf(role int, name string) record.UUID {
	w.t.Helper()
	q, p := w.net.b.claim(role, name)
	w.net.mu.Lock()
	w.net.plans[q.Operation] = p
	w.net.mu.Unlock()
	q.Document.Internal.Intent = createIntent(p)
	if err := w.net.send(role, roleA, q); err != nil {
		w.t.Logf("the request: %v", err)
	}
	w.net.settle()
	return q.Operation
}

// toldC is what C's client was answered for operation, and whether that is an effect.
func (w *powerWorld) toldC(operation record.UUID) (s origin.Status, effect bool) {
	w.t.Helper()
	return w.toldAt(roleC, operation)
}

func (w *powerWorld) toldAt(role int, operation record.UUID) (s origin.Status, effect bool) {
	w.t.Helper()
	o, err := w.nodes[role].r.Origin()
	if err != nil {
		return s, false
	}
	s, _ = o.Status(operation)
	return s, s.State == origin.Replied && !s.NoEffect && s.Denied == nil
}

// A write of C with A's power cut at each sync of A, alone or with B, on disks that keep,
// tear or lose at random what was not synced. Held against what C's client was answered:
// an answered write is read, once, as a COMMIT of C under its operation, or the recovery is
// refused by a name; it never reads nothing. What is read is this write and no other, and
// a second recovery from the same evidence says the same.
func TestAnAnsweredWriteOfAnotherOriginOnEachDisk(t *testing.T) {
	for _, mode := range []vfs.LossMode{vfs.Keep, vfs.Tear, vfs.Random} {
		for _, both := range []bool{false, true} {
			t.Run(fmt.Sprintf("mode %d, B too %v", mode, both), func(t *testing.T) {
				t.Parallel()
				c := cutsOfA{t: t, mode: mode, both: both, refusals: map[string]int{}}
				for at := 1; c.cutAt(at); at++ {
				}
				t.Logf("%d read nothing, %d read the write, %d answered, refused %v", c.none, c.read, c.answered, c.refusals)
				if c.answered == 0 || c.read == 0 {
					t.Fatal("no cut is behind an answer, or no recovery read the write")
				}
			})
		}
	}
}

// cutsOfA counts what the recoveries behind the cuts of one test said.
type cutsOfA struct {
	t                    *testing.T
	mode                 vfs.LossMode
	both                 bool
	none, read, answered int
	refusals             map[string]int
	hideC                bool // C's disk is not handed in
	tornC                bool // C's journal and disk end before its choice
	ofC                  bool // the power that is cut at a sync is C's; A's is cut behind it
}

// cutAt runs one world whose A loses its power at its at-th sync behind C's request, and
// judges the recovery. It reports false once the write went through without a cut.
func (c *cutsOfA) cutAt(at int) (cut bool) {
	t := c.t
	w := newPowerWorld(t, 504, c.mode)
	if !w.begin() || !w.work(1) {
		t.Fatal("dark")
	}
	p := w.power[roleA]
	if c.ofC {
		p = w.power[roleC]
	}
	p.mu.Lock()
	p.at = p.syncs + at
	p.mu.Unlock()
	launch := w.nodes[roleC].launch
	operation := w.asksOfC("three")
	cut = p.on(false) != nil
	told, effect := w.toldC(operation)
	w.net.lose.set(nil)
	w.cut(c.both)
	if c.hideC {
		w.hideC()
	}
	say := func() (string, []origintxn.OwnWrite, error) {
		in := w.othersInput(true)
		if c.tornC {
			in, _ = w.withoutCsChoice()
		}
		r, err := origintxn.Recover(in)
		if err != nil {
			return err.Error(), nil, err
		}
		return fmt.Sprint(len(r.OthersWrites()), len(r.OwnWrites())), r.OthersWrites(), nil
	}
	first, got, refused := say()
	if again, _, _ := say(); again != first {
		t.Fatalf("cut %d: two recoveries from the same evidence: %s, then %s", at, first, again)
	}
	c.judge(at, got, refused, cOf{operation, launch, told, effect})
	if effect {
		c.answered++
	}
	return cut
}

// answeredOfC is a world in which a write of C went its whole way and was answered, and
// then A and B lost their power.
func answeredOfC(t *testing.T, seed uint64) *powerWorld {
	t.Helper()
	w := newPowerWorld(t, seed, vfs.Lose)
	if !w.begin() {
		t.Fatal("dark")
	}
	if _, effect := w.toldC(w.asksOfC("three")); !effect {
		t.Fatal("C's client was not answered")
	}
	w.cut(true)
	return w
}

// hideC leaves C's sealed disk, and so its journal, out of the evidence.
func (w *powerWorld) hideC() {
	c := w.nodes[roleC].launch.Node
	w.hide = func(e *runEvidence) {
		e.Disks = slices.DeleteFunc(e.Disks, func(d sealedDisk) bool { return d.Reporter.Node == c })
	}
}

// With C's disk not handed in the recovery waits, with the reading and without it (O1 of
// the review of slice 5a; before that, A's certificates decided here, and this test was
// TestWithoutTheOriginsDiskTheCertificateDecides). A's certificates alone never let it go
// on: nothing but C's own disk says how far A's stream went. The wait says so.
func TestWithoutTheOriginsDiskTheRecoveryWaits(t *testing.T) {
	w := answeredOfC(t, 505)
	w.hideC()
	if _, err := origintxn.Recover(w.othersInput(false)); !errors.Is(err, origintxn.ErrWaiting) || !strings.Contains(err.Error(), "no journal of the admitted origin") {
		t.Fatalf("without the reading: %v", err)
	}
	_, err := origintxn.Recover(w.othersInput(true))
	if !errors.Is(err, origintxn.ErrWaiting) || !strings.Contains(err.Error(), "A's certificates alone do not decide") {
		t.Fatalf("without C's disk: %v", err)
	}
}

// The same on every disk: C's disk is not handed in, and A's power is cut at each sync
// behind C's request. Every recovery waits; none reads the write, and none reads nothing.
// (Before O1's cure an answered write was read by A's certificate here.)
func TestWithoutTheOriginsDiskEveryRecoveryWaitsOnEachDisk(t *testing.T) {
	for _, mode := range []vfs.LossMode{vfs.Keep, vfs.Tear, vfs.Random} {
		for _, both := range []bool{false, true} {
			t.Run(fmt.Sprintf("mode %d, B too %v", mode, both), func(t *testing.T) {
				t.Parallel()
				c := cutsOfA{t: t, mode: mode, both: both, refusals: map[string]int{}, hideC: true}
				for at := 1; c.cutAt(at); at++ {
				}
				t.Logf("%d read nothing, %d read the write, %d answered, refused %v", c.none, c.read, c.answered, c.refusals)
				if c.answered == 0 || c.read != 0 || c.none != 0 || len(c.refusals) != 1 || c.refusals["waiting"] == 0 {
					t.Fatal("no cut is behind an answer, or a recovery without C's disk did not wait")
				}
			})
		}
	}
}

// withoutCsChoice is the evidence with C's journal and C's sealed disk ending before C's
// first choice, as after a lost end. cut is false if C's journal has no choice.
func (w *powerWorld) withoutCsChoice() (in origintxn.RecoverInput, cut bool) {
	w.t.Helper()
	c := w.nodes[roleC].launch.Node
	in = w.othersInput(true)
	for i, j := range in.Journals {
		for k, raw := range j.Frames {
			r, err := record.DecodeNormal(raw)
			if err != nil {
				w.t.Fatal(err)
			}
			if _, choice := r.Payload.(record.OriginChoice); choice && j.Node == c && !cut {
				in.Journals[i].Frames, cut = j.Frames[:k], true
				shortenDisk(w.t, &in, c, uint64(k))
			}
		}
	}
	return in, cut
}

// H4 of the review of part 10's text: C's journal and C's sealed disk end before the
// choice, and A's journal has the certificate. The certificate decides, as with C's disk
// not handed in: the same write, the same slot, the same history. The recovery does not
// take the slot for one without effect, and it is not refused for the journal's lost end.
func TestACertificateDecidesOverAJournalThatLostItsChoice(t *testing.T) {
	w := answeredOfC(t, 506)
	whole, err := origintxn.Recover(w.othersInput(true))
	if err != nil || len(whole.OthersWrites()) != 1 {
		t.Fatalf("with C's whole disk: %v", err)
	}
	in, cut := w.withoutCsChoice()
	if !cut {
		t.Fatal("C's journal has no choice")
	}
	r, err := origintxn.Recover(in)
	if err != nil {
		t.Fatalf("C's journal without its choice: %v", err)
	}
	got, with := r.OthersWrites(), whole.OthersWrites()[0]
	if len(got) != 1 || !got[0].Commit || got[0].Grant != with.Grant || got[0].Serial != with.Serial || got[0].Origin != with.Origin || r.Baseline() != whole.Baseline() {
		t.Fatalf("read %+v under history %x, from whole disks %+v under %x", got, r.Baseline(), with, whole.Baseline())
	}
	in.OthersWrites = false
	if _, err := origintxn.Recover(in); err == nil {
		t.Fatal("without the reading the recovery began")
	}
}

// The same on every disk: A's power is cut at each sync behind C's request, and C's journal
// and disk end before C's choice wherever it has one. An answered write is read or the
// recovery is refused by a name.
func TestAnAnsweredWriteOverAJournalThatLostItsChoiceOnEachDisk(t *testing.T) {
	for _, mode := range []vfs.LossMode{vfs.Keep, vfs.Tear, vfs.Random} {
		for _, both := range []bool{false, true} {
			t.Run(fmt.Sprintf("mode %d, B too %v", mode, both), func(t *testing.T) {
				t.Parallel()
				c := cutsOfA{t: t, mode: mode, both: both, refusals: map[string]int{}, tornC: true}
				for at := 1; c.cutAt(at); at++ {
				}
				t.Logf("%d read nothing, %d read the write, %d answered, refused %v", c.none, c.read, c.answered, c.refusals)
				if c.answered == 0 || c.read == 0 {
					t.Fatal("no cut is behind an answer, or no recovery read the write")
				}
			})
		}
	}
}

// shortenDisk makes the sealed disk of node say that its own journal ends at through, and
// nothing of other journals.
func shortenDisk(t *testing.T, in *origintxn.RecoverInput, node record.UUID, through uint64) {
	t.Helper()
	found := false
	for i, wt := range in.Witnesses {
		if wt.Disk.Node != node {
			continue
		}
		for k, e := range wt.Disk.Ends {
			if e.Stream.Origin != node {
				continue
			}
			for q := range e.Frames {
				if q > through {
					delete(e.Frames, q)
				}
			}
			e.Through, found = through, true
			in.Witnesses[i].Disk.Ends[k] = e
		}
		in.Witnesses[i].Disk.Statements = nil
	}
	if !found {
		t.Fatal("no sealed disk of the node with its own journal")
	}
}

// cOf is C's write as its client saw it.
type cOf struct {
	operation record.UUID
	launch    record.Launch
	told      origin.Status
	effect    bool
}

// judge holds what one recovery read, or its refusal, against what C's client was answered.
func (c *cutsOfA) judge(at int, got []origintxn.OwnWrite, refused error, w cOf) {
	t := c.t
	switch {
	case refused != nil:
		name := ""
		for n, e := range map[string]error{"waiting": origintxn.ErrWaiting, "unsupported": origintxn.ErrUnsupported, "contradiction": origintxn.ErrContradiction, "own undecided": origintxn.ErrOwnUndecided} {
			if errors.Is(refused, e) {
				name = n
			}
		}
		if name == "" || name == "unsupported" {
			t.Fatalf("cut %d: a refusal without a name, or of a write that is read now: %v", at, refused)
		}
		c.refusals[name]++
	case len(got) == 0 && w.effect:
		t.Fatalf("cut %d: C's client was answered %+v, and the recovery reads no write", at, w.told)
	case len(got) == 0:
		c.none++
	case len(got) != 1 || got[0].Operation != w.operation || got[0].Origin != w.launch:
		t.Fatalf("cut %d: the recovery reads %+v for w.operation %v of %v", at, got, w.operation, w.launch)
	case w.effect && !got[0].Commit:
		t.Fatalf("cut %d: C's client was answered %+v, and the recovery reads %+v", at, w.told, got[0])
	case w.told.State == origin.Replied && w.told.NoEffect && got[0].Commit:
		t.Fatalf("cut %d: C's client was answered no w.effect, and the recovery reads a COMMIT", at)
	default:
		c.read++
	}
}

// withoutC is in with nothing of C's node: no journal and no sealed disk.
func withoutC(in origintxn.RecoverInput, c record.UUID) origintxn.RecoverInput {
	in.Journals = slices.DeleteFunc(slices.Clone(in.Journals), func(j origintxn.Journal) bool { return j.Node == c })
	in.Witnesses = slices.DeleteFunc(slices.Clone(in.Witnesses), func(w origintxn.Witness) bool { return w.Disk.Node == c })
	return in
}

// A choice in a copy of C's stream counts as in C's journal (part 10, item 2): with C's
// disk gone and a copy of what C's journal had for the authority, under the name of C's
// memory holder, which is A, the write is read with its result as from C's disk.
func TestAChoiceInACopyOfTheOriginsStreamCounts(t *testing.T) {
	w := answeredOfC(t, 507)
	c := w.nodes[roleC].launch.Node
	in := w.othersInput(true)
	whole, err := origintxn.Recover(in)
	if err != nil || len(whole.OthersWrites()) != 1 {
		t.Fatalf("with C's disk: %v", err)
	}
	old := in.Predecessors[len(in.Predecessors)-1]
	hash, err := record.NormalAuthorityHash(old)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(in.Journals, func(j origintxn.Journal) bool { return j.Node == c })
	copied := withoutC(in, c)
	copied.Equivalents = append(slices.Clone(in.Equivalents), origintxn.Equivalent{Authority: hash, Holder: old.Sequencer, Missing: c, Frames: in.Journals[i].Frames})
	r, err := origintxn.Recover(copied)
	if err != nil {
		t.Fatalf("with the copy: %v", err)
	}
	got, with := r.OthersWrites(), whole.OthersWrites()[0]
	if len(got) != 1 || !got[0].Commit || got[0].Result == nil || got[0].Grant != with.Grant || r.Baseline() != whole.Baseline() {
		t.Fatalf("with the copy the recovery read %+v", got)
	}
}

// H3 of the review of part 10's text: a slot that a recovery decided from C's journal
// alone, with no certificate of A, is among what the successor keeps before it serves
// (Recovered.Volatile): a copy of C's journal under the name of its memory holder. With
// that copy a later recovery without C's disk decides the same; without it that recovery
// waits for C's disk, by name. Where A's certificates have every chosen slot, nothing more
// is kept.
func TestWhatARecoveryDecidedFromOneDiskIsKept(t *testing.T) {
	kept, certified := 0, 0
	for at := 1; ; at++ {
		w := newPowerWorld(t, 508, vfs.Lose)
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
		in := w.othersInput(true)
		if first, err := origintxn.Recover(in); err == nil && len(first.OthersWrites()) == 1 {
			lost, _ := w.withoutCsChoice()
			if keptOfC(t, at, in, first, w.nodes[roleC].launch.Node, lost) {
				kept++
			} else {
				certified++
			}
		}
		if !cut {
			break
		}
	}
	t.Logf("%d cuts kept a copy, at %d A's certificates decided alone", kept, certified)
	if kept == 0 || certified == 0 {
		t.Fatal("no cut left a choice of C without a certificate, or none left one with it")
	}
}

// keptOfC holds what the recovery first, over in, keeps of C's journal against what a later
// recovery needs. It reports whether a copy was needed. Without C's disk and without a copy
// a later recovery waits. With the copy it decides the same. Where nothing is kept, A's
// certificate has the slot: it decides the same over a journal of C that lost its choice.
func keptOfC(t *testing.T, at int, in origintxn.RecoverInput, first *origintxn.Recovered, c record.UUID, lost origintxn.RecoverInput) (needed bool) {
	t.Helper()
	copies := slices.DeleteFunc(first.Volatile(), func(e origintxn.Equivalent) bool { return e.Missing != c })
	later := withoutC(in, c)
	if _, alone := origintxn.Recover(later); !errors.Is(alone, origintxn.ErrWaiting) || !strings.Contains(alone.Error(), "A's certificates alone") {
		t.Fatalf("cut %d: without C's disk and without a copy: %v", at, alone)
	}
	// For C each time the place where the cut ended (O3), last, and before it a copy of
	// C's frames only where a slot needs them (the copy first since W1's cure).
	if len(copies) == 0 {
		t.Fatalf("cut %d: the recovery keeps nothing for C", at)
	}
	place := copies[len(copies)-1]
	if len(copies) > 2 || place.Holder != in.Predecessors[len(in.Predecessors)-1].Sequencer || place.EndsAt == nil || *place.EndsAt != first.OthersWrites()[0].Serial {
		t.Fatalf("cut %d: the recovery keeps %+v", at, copies)
	}
	needed = len(copies) == 2 && len(copies[0].Frames) > 0 && copies[0].EndsAt == nil
	if !needed {
		later = lost
	}
	later.Equivalents = append(slices.Clone(later.Equivalents), copies...)
	again, err := origintxn.Recover(later)
	if err != nil {
		t.Fatalf("cut %d: frames kept %v, and a later recovery without C's choice on its disk: %v", at, needed, err)
	}
	was, is := first.OthersWrites()[0], again.OthersWrites()
	if len(is) != 1 || is[0].Grant != was.Grant || is[0].Commit != was.Commit || again.Baseline() != first.Baseline() {
		t.Fatalf("cut %d: frames kept %v, and the later recovery read %+v, at first %+v", at, needed, is, was)
	}
	return needed
}

// C's own power is cut at each sync of C behind its request, and then A's, alone or with
// B: the recovery reads C's disk as the cut left it. An answered write is read or the
// recovery is refused by a name, with C's disk and without it.
func TestAnAnsweredWriteWithTheOriginsPowerCutOnEachDisk(t *testing.T) {
	for _, mode := range []vfs.LossMode{vfs.Keep, vfs.Tear, vfs.Random} {
		for _, hide := range []bool{false, true} {
			t.Run(fmt.Sprintf("mode %d, without C's disk %v", mode, hide), func(t *testing.T) {
				t.Parallel()
				c := cutsOfA{t: t, mode: mode, both: hide, refusals: map[string]int{}, ofC: true, hideC: hide}
				for at := 1; c.cutAt(at); at++ {
				}
				t.Logf("%d read nothing, %d read the write, %d answered, refused %v", c.none, c.read, c.answered, c.refusals)
				if c.read == 0 && len(c.refusals) == 0 {
					t.Fatal("no cut of C left a grant behind")
				}
			})
		}
	}
}

// O2: the check of a journal against its own sealed disk stays in force for a node whose
// journal lacks a certified choice. Here C's journal as it is handed in ends before its
// choice, and C's sealed disk still has the choice: the journal was not read whole, and the
// recovery waits for the frame by name. A's certificate does not stand in for it.
func TestAJournalShorterThanItsSealedDiskWaitsAlsoWithACertificate(t *testing.T) {
	w := answeredOfC(t, 509)
	c := w.nodes[roleC].launch.Node
	in := w.othersInput(true)
	cut := false
	for i, j := range in.Journals {
		for k, raw := range j.Frames {
			r, err := record.DecodeNormal(raw)
			if err != nil {
				t.Fatal(err)
			}
			if _, choice := r.Payload.(record.OriginChoice); choice && j.Node == c && !cut {
				in.Journals[i].Frames, cut = j.Frames[:k], true
			}
		}
	}
	_, err := origintxn.Recover(in)
	if !cut || !errors.Is(err, origintxn.ErrWaiting) || !strings.Contains(err.Error(), "is on its sealed disk and not in its journal") {
		t.Fatalf("cut %v: %v", cut, err)
	}
}
