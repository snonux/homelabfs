package normalnode

import (
	"fmt"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/vfs"
)

// O3 of the review of slice 5a: two recoveries over other disks never say otherwise. One
// write of C, A's power cut at each sync behind C's request. Then recoveries over every
// subset of the three disks, each disk also in an older state, one behind the other in
// every order of two and of three; a later one has what the one before kept
// (Recovered.Volatile), as a successor keeps it before it serves. One oracle judges all.

// diskState is how one node's disk is handed in.
type diskState int

const (
	asItIs    diskState = iota
	notHanded           // the disk is not in the evidence
	older               // A: before its certificate. C: before its choice.
	oldest              // A: before its grant to C. C: before its fragment.
)

// orderEvidence is one choice of disks: A's, B's and C's state.
type orderEvidence struct{ a, b, c diskState }

func (e orderEvidence) String() string {
	name := []string{"as it is", "not handed in", "older", "oldest"}
	return fmt.Sprintf("A %s, B %s, C %s", name[e.a], name[e.b], name[e.c])
}

// rolledBack reports that both disks which know of the write are in an older state. Such
// evidence is what the closure looked like at an earlier moment: nothing in it tells that a
// write came later, so no recovery can be asked to find it.
func (e orderEvidence) rolledBack() bool { return e.a >= older && e.c >= older }

// firstFrameOf finds, in the journal of node, the first frame for which is reports true: its
// index and its sequence. index is -1 if there is none.
func firstFrameOf(t *testing.T, in origintxn.RecoverInput, node record.UUID, is func(record.NormalRecord) bool) (index int, sequence uint64) {
	t.Helper()
	for _, j := range in.Journals {
		if j.Node != node {
			continue
		}
		for k, raw := range j.Frames {
			r, err := record.DecodeNormal(raw)
			if err != nil {
				t.Fatal(err)
			}
			if is(r) {
				return k, r.Sequence
			}
		}
	}
	return -1, 0
}

// olderDisk is in with the disk of node in an older state: its journal ends before the
// frame at index, its own stream on its sealed disk before sequence, it saw no slot
// selected, and of A's stream it names nothing from aSequence on (zero: no limit). A's
// ledger has only what its journal has.
func olderDisk(in origintxn.RecoverInput, node, a record.UUID, index int, sequence, aSequence uint64) origintxn.RecoverInput {
	out := in
	out.Journals, out.Witnesses = slices.Clone(in.Journals), slices.Clone(in.Witnesses)
	kept := map[string]bool{}
	for i, j := range out.Journals {
		if j.Node == node {
			out.Journals[i].Frames = slices.Clone(j.Frames[:index])
			for _, raw := range out.Journals[i].Frames {
				kept[string(raw)] = true
			}
		}
	}
	before := func(stream record.OriginStream, at uint64) bool {
		return stream.Origin == node && at < sequence || stream.Origin == a && node != a && (aSequence == 0 || at < aSequence) || stream.Origin != node && stream.Origin != a
	}
	for i, wt := range out.Witnesses {
		if wt.Disk.Node != node {
			continue
		}
		d := wt.Disk
		d.Selected, d.Ends = 0, slices.Clone(d.Ends)
		for k, e := range d.Ends {
			frames, through := map[uint64]record.NormalRef{}, uint64(0)
			for q, ref := range e.Frames {
				if before(e.Stream, q) {
					frames[q], through = ref, max(through, q)
				}
			}
			e.Frames, e.Through = frames, through
			d.Ends[k] = e
		}
		d.Statements = slices.DeleteFunc(slices.Clone(d.Statements), func(s selection.Statement) bool {
			if s.Frame != nil {
				return !before(s.Stream, s.Frame.Sequence)
			}
			return !before(s.Stream, s.Through)
		})
		wt.Disk = d
		wt.Ledger = slices.DeleteFunc(slices.Clone(wt.Ledger), func(raw []byte) bool { return !kept[string(raw)] })
		out.Witnesses[i] = wt
	}
	return out
}

// diskOrders is one history, cut at one sync, with the places at which its disks can be
// older.
type diskOrders struct {
	t        *testing.T
	at       int
	in       origintxn.RecoverInput
	a, b, c  record.UUID
	answered bool
	// The first grant of A to C and its certificate in A's journal, C's first fragment and
	// choice in its own: index and sequence, index -1 if there is none.
	grant, certificate, fragment, choice [2]uint64
	has                                  [4]bool // of those four
}

func newDiskOrders(t *testing.T, w *powerWorld, at int, answered bool) *diskOrders {
	o := &diskOrders{t: t, at: at, in: w.othersInput(true), answered: answered,
		a: w.nodes[roleA].launch.Node, b: w.nodes[roleB].launch.Node, c: w.nodes[roleC].launch.Node}
	find := func(n int, node record.UUID, is func(any) bool) [2]uint64 {
		index, sequence := firstFrameOf(t, o.in, node, func(r record.NormalRecord) bool { return is(r.Payload) })
		o.has[n] = index >= 0
		return [2]uint64{uint64(max(index, 0)), sequence}
	}
	o.grant = find(0, o.a, func(p any) bool { g, ok := p.(record.NormalGrant); return ok && g.OriginLaunch.Node == o.c })
	o.certificate = find(1, o.a, func(p any) bool { _, ok := p.(record.SlotSelection); return ok })
	o.fragment = find(2, o.c, func(p any) bool { _, ok := p.(record.OriginFragment); return ok })
	o.choice = find(3, o.c, func(p any) bool { _, ok := p.(record.OriginChoice); return ok })
	return o
}

// evidence builds the input for e. ok is false if a disk has no such older state.
func (o *diskOrders) evidence(e orderEvidence) (in origintxn.RecoverInput, ok bool) {
	in = o.in
	hide := func(node record.UUID) {
		in.Journals = slices.DeleteFunc(slices.Clone(in.Journals), func(j origintxn.Journal) bool { return j.Node == node })
		in.Witnesses = slices.DeleteFunc(slices.Clone(in.Witnesses), func(w origintxn.Witness) bool { return w.Disk.Node == node })
	}
	switch {
	case e.a == older && o.has[1]:
		in = olderDisk(in, o.a, o.a, int(o.certificate[0]), o.certificate[1], 0)
	case e.a == oldest && o.has[0]:
		in = olderDisk(in, o.a, o.a, int(o.grant[0]), o.grant[1], 0)
	case e.a == notHanded:
		hide(o.a)
	case e.a != asItIs:
		return in, false
	}
	switch {
	case e.c == older && o.has[3]:
		limit := uint64(0) // C had the grant before it chose, and the certificate only behind
		if o.has[1] {
			limit = o.certificate[1]
		}
		in = olderDisk(in, o.c, o.a, int(o.choice[0]), o.choice[1], limit)
	case e.c == oldest && o.has[2] && o.has[0]:
		in = olderDisk(in, o.c, o.a, int(o.fragment[0]), o.fragment[1], o.grant[1])
	case e.c == notHanded:
		hide(o.c)
	case e.c != asItIs:
		return in, false
	}
	if e.b == notHanded {
		hide(o.b)
	}
	return in, true
}

// orderStep is one recovery of a sequence: what it read, and what it kept for the next.
type orderStep struct {
	e    orderEvidence
	read string // look5aRead's words
	kept []origintxn.Equivalent
}

// recoverOver runs one recovery over e with what the step before kept, if A's disk is the
// same one: the copies are on A's disk. ok is false if e does not exist in this world.
func (o *diskOrders) recoverOver(e orderEvidence, before *orderStep) (step orderStep, ok bool) {
	in, ok := o.evidence(e)
	if !ok {
		return step, false
	}
	if before != nil {
		in.Equivalents = append(slices.Clone(in.Equivalents), before.kept...)
	}
	step.e = e
	step.read, _ = look5aRead(in)
	if r, err := origintxn.Recover(in); err == nil {
		step.kept = r.Volatile()
	} else if before != nil {
		step.kept = before.kept // it began nothing, and what was kept stays on the disk
	}
	return step, true
}

func decided(read string) bool { return read != "waits" && read != "refused" }

// The oracle, for a sequence of recoveries over one history:
//   - A first recovery never reads no write where C's client was answered, unless both
//     disks that know of the write are in an older state (rolledBack).
//   - Two recoveries of a sequence that both decide say the same, where A's disk is the
//     same one in both. A sequence in which A's disk changes is a disk of A that came back
//     behind what a successor wrote on it; it is run and not compared.
//   - What is read is "nothing", COMMIT or DECLINE, or a wait or refusal: never two writes.
func (o *diskOrders) judge(steps []orderStep, counts map[string]int) {
	first := steps[0]
	if len(steps) == 1 && o.answered && decided(first.read) && first.read != "COMMIT" && !first.e.rolledBack() {
		o.t.Fatalf("cut %d: C's client was answered, and a recovery over %v reads %s", o.at, first.e, first.read)
	}
	last := steps[len(steps)-1]
	if decided(last.read) && last.read != "nothing" && last.read != "COMMIT" && last.read != "DECLINE" {
		o.t.Fatalf("cut %d: a recovery over %v reads %s", o.at, last.e, last.read)
	}
	for _, earlier := range steps[:len(steps)-1] {
		if !decided(earlier.read) || !decided(last.read) {
			continue
		}
		counts["pairs compared"]++
		if earlier.read != last.read {
			o.t.Fatalf("cut %d (answered %v): over %v the recovery reads %s, and behind it over %v it reads %s", o.at, o.answered, earlier.e, earlier.read, last.e, last.read)
		}
	}
}

// orders runs every sequence of up to three recoveries in which A's disk is the same one.
func (o *diskOrders) orders(counts map[string]int) {
	var others []orderEvidence
	for _, b := range []diskState{asItIs, notHanded} {
		for _, c := range []diskState{asItIs, notHanded, older, oldest} {
			others = append(others, orderEvidence{b: b, c: c})
		}
	}
	for _, a := range []diskState{asItIs, notHanded, older, oldest} {
		for _, x := range others {
			x.a = a
			one, ok := o.recoverOver(x, nil)
			if !ok {
				continue
			}
			counts[one.read]++
			o.judge([]orderStep{one}, counts)
			for _, y := range others {
				y.a = a
				two, ok := o.recoverOver(y, &one)
				if !ok || !decided(one.read) {
					continue
				}
				o.judge([]orderStep{one, two}, counts)
				for _, z := range others {
					z.a = a
					if three, ok := o.recoverOver(z, &two); ok {
						o.judge([]orderStep{one, two, three}, counts)
					}
				}
			}
		}
	}
}

func TestRecoveriesInEveryOrderOverEverySubsetOfDisksSayTheSame(t *testing.T) {
	counts := map[string]int{}
	for at := 1; ; at++ {
		w := newPowerWorld(t, 560, vfs.Lose)
		if !w.begin() || !w.work(1) {
			t.Fatal("dark")
		}
		p := w.power[roleA]
		p.mu.Lock()
		p.at = p.syncs + at
		p.mu.Unlock()
		operation := w.asksOfC("three")
		cut := w.dark()
		_, answered := w.toldC(operation)
		w.net.lose.set(nil)
		w.cut(true)
		if answered {
			counts["cuts behind an answer"]++
		}
		newDiskOrders(t, w, at, answered).orders(counts)
		if !cut {
			break
		}
	}
	t.Logf("%v", counts)
	if counts["cuts behind an answer"] == 0 || counts["COMMIT"] == 0 || counts["nothing"] == 0 || counts["waits"] == 0 || counts["pairs compared"] == 0 {
		t.Fatal("the worlds did not reach an answer, a COMMIT, no write, a wait, or a pair to compare")
	}
}

// Behind a first recovery that decided, a later one with A's and B's disks as they are
// decides the same without a wait, whatever state C's disk is in then: as it is, older or
// oldest. With C's disk not handed in it decides the same if the first kept a copy of C's
// frames (H3), and else it waits (O1): the record of the place stands for no disk. Asked
// where the first read no write over a disk of C without its choice (O3) and where it read
// a COMMIT, at every cut that has such a state.
func TestALaterRecoveryDecidesAsTheFirstWhateverCsDiskIs(t *testing.T) {
	counts := map[string]int{}
	for at := 1; ; at++ {
		w := newPowerWorld(t, 561, vfs.Lose)
		if !w.begin() || !w.work(1) {
			t.Fatal("dark")
		}
		p := w.power[roleA]
		p.mu.Lock()
		p.at = p.syncs + at
		p.mu.Unlock()
		operation := w.asksOfC("three")
		cut := w.dark()
		_, answered := w.toldC(operation)
		w.net.lose.set(nil)
		w.cut(true)
		o := newDiskOrders(t, w, at, answered)
		for _, c1 := range []diskState{asItIs, older, oldest} {
			first, ok := o.recoverOver(orderEvidence{c: c1}, nil)
			if !ok || !decided(first.read) {
				continue
			}
			for _, c2 := range []diskState{asItIs, notHanded, older, oldest} {
				later, ok := o.recoverOver(orderEvidence{c: c2}, &first)
				if !ok {
					continue
				}
				copied := slices.ContainsFunc(first.kept, func(e origintxn.Equivalent) bool { return e.Missing == o.c && e.EndsAt == nil })
				if c2 == notHanded && !copied && later.read == "waits" {
					counts["waits for C's disk"]++
					continue
				}
				if later.read != first.read {
					t.Fatalf("cut %d: over %v the recovery reads %s, and behind it over %v it reads %s", at, first.e, first.read, later.e, later.read)
				}
				counts[first.read+" then the same"]++
			}
		}
		if !cut {
			break
		}
	}
	t.Logf("%v", counts)
	if counts["COMMIT then the same"] == 0 || counts["nothing then the same"] == 0 || counts["waits for C's disk"] == 0 {
		t.Fatal("no first recovery read a COMMIT, or none read no write, or no later one waited for C's disk")
	}
}

// O3 with a disk of A that is older than at the first recovery: the first read a COMMIT
// with every disk as it is, and behind it A's disk comes back before its certificate or
// before its grant. With what the first kept, the later recovery never reads no write: it
// reads the COMMIT from C's journal, or waits, or is refused. (lineage.reaches is the last
// guard behind these and has its own test: on these disks an earlier check answers first.)
func TestBehindARecoveryAnOlderDiskOfANeverReadsNoWrite(t *testing.T) {
	w := answeredOfC(t, 562)
	o := newDiskOrders(t, w, 0, true)
	first, ok := o.recoverOver(orderEvidence{}, nil)
	if !ok || first.read != "COMMIT" {
		t.Fatalf("the first recovery reads %s", first.read)
	}
	reads := map[string]int{}
	for _, a := range []diskState{older, oldest} {
		for _, c := range []diskState{asItIs, notHanded, older, oldest} {
			later, ok := o.recoverOver(orderEvidence{a: a, c: c}, &first)
			if !ok {
				t.Fatalf("no such state: %v", orderEvidence{a: a, c: c})
			}
			if decided(later.read) && later.read != "COMMIT" {
				t.Fatalf("behind a COMMIT, over %v the recovery reads %s", later.e, later.read)
			}
			reads[later.read]++
		}
	}
	if reads["COMMIT"] == 0 || reads["waits"] == 0 || reads["refused"] == 0 {
		t.Fatalf("the states did not reach a COMMIT, a wait and a refusal: %v", reads)
	}
}
