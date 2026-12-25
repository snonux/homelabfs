package origintxn

import (
	"bytes"
	"cmp"
	"errors"
	"maps"
	"reflect"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/recovery/survey"
)

// Independent review of b57b5da8 (REVIEW-ad5-origintxn.md on ad5-review-origintxn). Here the
// witnesses are made by survey.Seal from all frames that a disk can have, acceptances
// included, and not by the helper of the author's tests.

// syncWorld is a world that notes when each frame of A's and B's memory roles was made. They are
// synced later than they are sent, each journal as a prefix.
type syncWorld struct {
	*world
	step  int
	made  map[record.NormalRef]int
	async map[record.NormalRef][]byte
}

func newSyncWorld(w *world) *syncWorld {
	return &syncWorld{world: w, made: map[record.NormalRef]int{}, async: map[record.NormalRef][]byte{}}
}

func (r *syncWorld) note() {
	r.step++
	add := func(ref record.NormalRef, raw []byte) {
		if raw == nil || !memoryOnly(ref.Kind) {
			return
		}
		if _, ok := r.made[ref]; !ok {
			r.made[ref], r.async[ref] = r.step, raw
		}
	}
	for ref, raw := range r.seq.frames {
		add(ref, raw)
	}
	for _, m := range r.mem {
		for _, h := range m.held {
			for _, d := range []decoded{h.prepared, h.choiceAccept, h.resultAccept} {
				add(d.ref, d.raw)
			}
		}
	}
}

func memoryOnly(kind uint16) bool {
	return grantKind(kind) || kind == record.NormalSelectionKind || kind == record.NormalAcceptanceKind
}

func (r *syncWorld) go1() bool {
	r.poll()
	r.note()
	ok := r.move()
	r.poll()
	r.note()
	return ok
}

// disk is what the disk of node has if durable has its origin's frames and of the memory roles
// those that synced takes. A synced frame of the origin takes the ones before it along.
func (r *syncWorld) disk(node record.UUID, durable [][]byte, synced func(record.NormalRef) bool) [][]byte {
	r.t.Helper()
	streams := map[record.OriginStream]map[uint64][]byte{}
	least := map[record.OriginStream]uint64{}
	put := func(ref record.NormalRef, raw []byte) {
		if streams[ref.Stream] == nil {
			streams[ref.Stream] = map[uint64][]byte{}
		}
		streams[ref.Stream][ref.Sequence] = raw
	}
	for _, raw := range durable {
		d := r.decoded(raw)
		put(d.ref, raw)
		least[d.ref.Stream] = max(least[d.ref.Stream], d.ref.Sequence)
	}
	for ref, raw := range r.async {
		if ref.Stream.Origin == node && (synced(ref) || ref.Sequence <= least[ref.Stream]) {
			put(ref, raw)
		}
	}
	var out [][]byte
	for _, frames := range streams {
		for n := uint64(1); frames[n] != nil; n++ { // a prefix
			out = append(out, frames[n])
		}
	}
	return out
}

// seal is the witness of node's disk for authority a.
func (r *syncWorld) sealDisk(a record.NormalAuthority, node record.UUID, frames [][]byte) Witness {
	r.t.Helper()
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		r.t.Fatal(err)
	}
	d := survey.Disk{}
	at := map[record.OriginStream]int{}
	w := Witness{Authority: hash}
	for _, raw := range frames {
		x := r.decoded(raw)
		if x.ref.Stream.Epoch != a.Volumes[0].Epoch {
			continue
		}
		i, ok := at[x.ref.Stream]
		if !ok {
			i = len(d.Journals)
			at[x.ref.Stream] = i
			d.Journals = append(d.Journals, survey.Journal{Stream: x.ref.Stream})
		}
		d.Journals[i].Frames = append(d.Journals[i].Frames, raw)
		if !slices.Contains(d.Lifetimes, x.ref.Creator) {
			d.Lifetimes = append(d.Lifetimes, x.ref.Creator)
		}
		if grantKind(x.ref.Kind) && x.ref.Creator == a.Sequencer {
			w.Ledger = append(w.Ledger, raw)
		}
	}
	for i := range d.Journals {
		slices.SortFunc(d.Journals[i].Frames, func(p, q []byte) int {
			return cmp.Compare(r.decoded(p).ref.Sequence, r.decoded(q).ref.Sequence)
		})
	}
	if len(d.Lifetimes) == 0 {
		d.Lifetimes = []record.Launch{{Node: node, Incarnation: id(0x99)}}
	}
	d.Reporter = d.Lifetimes[0]
	report, err := survey.Seal(a, record.TransitionPromise{PredecessorAuthority: hash}, d)
	if err != nil {
		r.t.Fatal(err)
	}
	if report.Disk.Unread != "" {
		r.t.Fatalf("the disk of %x: %s", node[:1], report.Disk.Unread)
	}
	w.Disk = report.Disk
	return w
}

// evidence is the input with every disk sealed for the authorities in logs.
func (r *syncWorld) evidence(in RecoverInput, synced func(record.NormalRef) bool) RecoverInput {
	r.t.Helper()
	in.Witnesses = nil
	for _, j := range in.Journals {
		frames := r.disk(j.Node, j.Frames, synced)
		for _, a := range in.Predecessors {
			in.Witnesses = append(in.Witnesses, r.sealDisk(a, j.Node, frames))
		}
	}
	return in
}

// hasCommit reports whether r has rid as a commit, answered or to be finished: the successor
// publishes the latter before it serves.
func hasCommit(r *Recovered, rid record.RequestID) bool {
	return slices.ContainsFunc(r.Transactions(), func(x RecoveredTransaction) bool {
		return x.ID.Request == rid && (x.Commit || x.Outcome != nil && x.Outcome.Outcome == record.TxnCommitted)
	})
}

func hasOutcome(r *Recovered, rid record.RequestID) bool {
	return slices.ContainsFunc(r.Transactions(), func(x RecoveredTransaction) bool { return x.ID.Request == rid && x.Outcome != nil })
}

func answered(t *testing.T, scenario int) (*syncWorld, record.RequestID, record.Launch) {
	t.Helper()
	w := newSyncWorld(scenarios[scenario].begin(t))
	rid := record.RequestID{Session: w.session, Number: 2}
	for w.told[rid].State != Committed {
		if !w.go1() {
			t.Fatal("request 2 has no answer")
		}
	}
	o := w.lw
	if scenarios[scenario].owner {
		o = w.la
	}
	return w, rid, o
}

// Request 2 was answered COMMITTED. A's and B's memory is gone, the origin's disk loses its last
// frames, at each depth, and A had synced its own frames up to each moment, also one volume
// further than the other. If the commit is gone without an error, no byte that is left may name a
// lost frame or the selection of a lost slot.
func TestReviewF2EveryDepthAndEverySyncedLedger(t *testing.T) {
	t.Parallel()
	for scenario := range 2 {
		t.Run(scenarios[scenario].name, func(t *testing.T) {
			t.Parallel()
			w, rid, o := answered(t, scenario)
			node, last := o.Node, w.step
			chain := maps.Clone(w.async)
			w.crash(w.la)
			w.crash(w.lb)
			base := w.input(w.next(w.la, w.lb))
			whole := slices.Clone(journalOf(t, base, node).Frames)
			silent, refused, whole1, resumed, first := 0, 0, 0, 0, 0
			for lost := 0; lost < len(whole); lost += 1 + lost/6 {
				base.Journals = slices.Clone(base.Journals)
				journalOf(t, base, node).Frames = whole[:len(whole)-lost]
				gone := map[record.NormalRef]bool{}
				for _, raw := range whole[len(whole)-lost:] {
					gone[w.decoded(raw).ref] = true
				}
				for _, raw := range chain { // the selections of lost choices
					d := w.decoded(raw)
					if p, ok := d.rec.Payload.(record.SlotSelection); ok && gone[p.Choice] {
						gone[d.ref] = true
					}
				}
				for one := 0; one <= last; one += 48 {
					for _, two := range []int{one, last} {
						synced := func(ref record.NormalRef) bool {
							if ref.Stream.Origin == node && scenarios[scenario].owner && lost > 0 {
								return false // the same disk, whose end is lost
							}
							if ref.Stream.Volume == w.v[0] {
								return w.made[ref] <= one
							}
							return w.made[ref] <= two
						}
						in := w.evidence(base, synced)
						r, err := Recover(in)
						switch {
						case err != nil:
							if lost == 0 {
								t.Fatalf("scenario %d, nothing lost, ledger %d %d: %v", scenario, one, two, err)
							}
							refused++
							continue
						case hasOutcome(r, rid):
							whole1++
							continue
						case hasCommit(r, rid):
							resumed++
							continue
						}
						if silent++; first == 0 {
							first = lost
						}
						for _, j := range in.Journals {
							for _, raw := range w.disk(j.Node, j.Frames, synced) {
								for ref := range gone {
									if bytes.Contains(raw, ref.SHA256[:]) {
										t.Fatalf("scenario %d, %d frames lost, ledger %d %d: silent, and the disk of %x names frame %d of kind %d", scenario, lost, one, two, j.Node[:1], ref.Sequence, ref.Kind)
									}
								}
							}
						}
					}
				}
			}
			t.Logf("scenario %d: %d refused, %d with the result, %d as an open commit that the successor finishes, %d gone without any trace (from %d of %d frames lost)", scenario, refused, whole1, resumed, silent, first, len(whole))
		})
	}
}

// Nothing is lost but memory: one launch ends at each step, or none (a planned change), and A's and B's frames
// are synced up to any earlier moment. Every such recovery decides and keeps each answer.
func TestReviewF2AnOrdinaryRecoveryDecides(t *testing.T) {
	t.Parallel()
	for scenario := range 2 {
		t.Run(scenarios[scenario].name, func(t *testing.T) {
			t.Parallel()
			runs, open := 0, 0
			for who := range 6 {
				for at := 0; ; at += 29 {
					w := newSyncWorld(scenarios[scenario].begin(t))
					more := true
					for range at {
						if more = w.go1(); !more {
							break
						}
					}
					if !more {
						break
					}
					for i, l := range []record.Launch{w.la, w.lb, w.lc, w.lw} {
						if i == who || who == 5 && i < 2 {
							w.crash(l)
						}
					}
					base := w.input(w.next(w.la, w.lb))
					for _, back := range []int{0, 2, 1000} {
						in := w.evidence(base, func(ref record.NormalRef) bool { return w.made[ref] <= w.step-back })
						r, err := Recover(in)
						if err != nil {
							t.Fatalf("scenario %d, launch %d ends at step %d, ledger %d behind: %v", scenario, who, at, back, err)
						}
						if err := w.kept(r); err != nil {
							t.Fatal(err)
						}
						runs++
					}
					if w.seq.cur != nil {
						open++
					}
				}
			}
			t.Logf("%d recoveries, %d crashes with an open slot", runs, open)
		})
	}
}

// open goes on until A has a slot that nobody chose.
func (r *syncWorld) open() record.NormalRef {
	r.t.Helper()
	for r.seq.cur == nil || r.chosen(r.seq.cur.grant.ref) {
		if !r.go1() {
			r.t.Fatal("no open slot")
		}
	}
	r.note()
	return r.seq.cur.grant.ref
}

func (r *syncWorld) end() {
	for r.go1() {
	}
}

func (r *syncWorld) successor(in RecoverInput) {
	r.t.Helper()
	h, err := Recover(in)
	if err != nil {
		r.t.Fatal(err)
	}
	if err := r.install(in.Successor, h); err != nil {
		r.t.Fatal(err)
	}
	r.note()
}

func all(record.NormalRef) bool { return true }

// F1. The history was recovered once, with every answer in it. The next A issues one grant, whose
// Baseline is the hash of that history, syncs it and ends. Then W's disk is set back into the first
// authority. The grant on A's disk names a history with the commit, so one without it is refused. Before the
// cure, 64 of 116 lengths returned it without an error.
func TestReviewF2TheBaselineOfAnOpenGrantIsCompared(t *testing.T) {
	t.Parallel()
	w := newSyncWorld(scenarios[0].begin(t))
	w.end()
	rid := record.RequestID{Session: w.session, Number: 2}
	if w.told[rid].State != Committed {
		t.Fatal("no answer")
	}
	w.crash(w.la)
	w.crash(w.lb)
	first := w.a.Volumes[0].Epoch
	synced := func(ref record.NormalRef) bool { return ref.Stream.Epoch != first }
	w.successor(w.evidence(w.input(w.next(w.la, w.lb)), synced))
	open := w.open()
	g := w.granted(w.async[open])
	w.crash(w.la)
	w.crash(w.lb)
	base := w.input(w.next(w.la, w.lb))
	good, err := Recover(w.evidence(base, synced))
	if err != nil || !hasCommit(good, rid) {
		t.Fatalf("nothing lost: %v", err)
	}
	whole := journalOf(t, base, w.lw.Node).Frames
	silent := 0
	for lost := 1; lost < len(whole); lost++ {
		journalOf(t, base, w.lw.Node).Frames = whole[:len(whole)-lost]
		in := w.evidence(base, synced)
		if !slices.ContainsFunc(in.Witnesses, func(x Witness) bool {
			return slices.ContainsFunc(x.Ledger, func(raw []byte) bool { return bytes.Equal(raw, g.raw) })
		}) {
			t.Fatal("the grant is not in the ledger that is handed in")
		}
		r, err := Recover(in)
		if err != nil || hasCommit(r, rid) {
			continue
		}
		if want, err := Recover(before(in, base.Predecessors)); err != nil || g.header.Baseline == want.baseline {
			t.Fatal("the grant names the same history; the test shows nothing", err)
		}
		silent++
	}
	t.Logf("%d of %d lengths: the answered commit is gone, no error, and a grant that was handed in has another baseline", silent, len(whole)-1)
	if silent != 0 {
		t.Fatal("an answered commit is lost without an error")
	}
}

// before is in for the first authority alone.
func before(in RecoverInput, all []record.NormalAuthority) RecoverInput {
	hash, _ := record.NormalAuthorityHash(all[0])
	in.Predecessors, in.Successor = all[:1], all[1]
	in.Witnesses = slices.DeleteFunc(slices.Clone(in.Witnesses), func(x Witness) bool { return x.Authority != hash })
	return in
}

// F2. C is dead since before the second authority was installed, so its disk cannot have a word about
// it. A ends with one open grant in its ledger. Every other disk is there, and no byte is lost.
// With the proof of C's end it decides; without it, or with a trace of C, it waits.
func TestReviewF2ANodeGoneBeforeTheAuthorityDoesNotStopRecovery(t *testing.T) {
	t.Parallel()
	w := newSyncWorld(scenarios[0].begin(t))
	w.end()
	w.gone[w.lc.Node] = true
	next, fence := w.next(w.la, w.lb), record.Hash{0xff, 1}
	next.FenceLineage = append(slices.Clone(next.FenceLineage), fence)
	w.successor(w.evidence(w.input(next), all)) // a planned change: A and B sealed their copies
	w.open()
	w.crash(w.la)
	in := w.evidence(w.input(w.next(w.la, w.lb)), all)
	hash, err := record.NormalAuthorityHash(next)
	if err != nil {
		t.Fatal(err)
	}
	c := slices.IndexFunc(in.Equivalents, func(e Equivalent) bool { return e.Authority == hash && e.Missing == w.lc.Node })
	at := slices.IndexFunc(in.Witnesses, func(x Witness) bool { return x.Authority == hash && x.Disk.Node == w.lb.Node })
	stream := w.journals(w.lc.Node, w.v[0])
	for name, x := range map[string]struct {
		fence record.Hash
		names *selection.Statement
		want  error
	}{
		"proven":                      {fence: fence},
		"an empty copy alone":         {want: ErrWaiting},
		"a fence after the authority": {fence: record.Hash{0xff, 2}, want: ErrWaiting},
		"a disk names a frame of C":   {fence, &selection.Statement{Stream: stream, Frame: &record.NormalRef{Stream: stream, Sequence: 1}}, ErrWaiting},
		"a disk names C's end":        {fence, &selection.Statement{Stream: stream, Through: 1}, ErrWaiting},
	} {
		one := in
		one.Equivalents, one.Witnesses = slices.Clone(in.Equivalents), slices.Clone(in.Witnesses)
		one.Equivalents[c].Fence = x.fence
		if x.names != nil {
			one.Witnesses[at].Disk.Statements = append(slices.Clone(one.Witnesses[at].Disk.Statements), *x.names)
		}
		r, err := Recover(one)
		if !errors.Is(err, x.want) {
			t.Errorf("%s: %v, want %v", name, err, x.want)
		} else if err == nil && (w.kept(r) != nil || len(r.Unledgered()) != 0) {
			t.Errorf("%s: %v, no ledger for %d authorities", name, w.kept(r), len(r.Unledgered()))
		}
	}
	in.Equivalents[c].Fence = fence
	// The same input without the ledger, though the sealed disk shows that there are grants.
	in.Witnesses = slices.Clone(in.Witnesses)
	for i := range in.Witnesses {
		in.Witnesses[i].Ledger = nil
	}
	if _, err := Recover(in); !errors.Is(err, ErrWaiting) {
		t.Fatalf("a forgotten ledger: %v, want waiting", err)
	}
}

// F3. B ends while a slot is open. All disks are there, so the slot has no effect, and the successor
// serves. Later W's disk dies; everything of W is in copies that were kept. The open slot of the first
// authority, long decided, is asked again. The successor's chosen grants rest on the history without
// it, so it does not wait; without such a grant it does.
func TestReviewF2ADecidedSlotIsNotAskedAgain(t *testing.T) {
	t.Parallel()
	w := newSyncWorld(scenarios[0].begin(t))
	for w.seq.serial < 9 {
		if !w.go1() {
			t.Fatal("too short")
		}
	}
	w.open()
	w.crash(w.lb)
	w.successor(w.evidence(w.input(w.next(w.la, w.lb)), all))
	w.end()
	again := w.input(w.next(w.la, w.lb))
	if _, err := Recover(w.evidence(again, all)); err != nil {
		t.Fatalf("with W's disk: %v", err)
	}
	again.Journals = slices.DeleteFunc(slices.Clone(again.Journals), func(j Journal) bool { return j.Node == w.lw.Node })
	if _, err := Recover(w.evidence(again, func(ref record.NormalRef) bool { return ref.Stream.Epoch != 7 })); err != nil {
		t.Fatalf("without W's disk, and the slot not in the ledger: %v", err)
	}
	r, err := Recover(w.evidence(again, all))
	if err != nil || w.kept(r) != nil {
		t.Fatalf("without W's disk: %v", err)
	}
	if want, err := Recover(w.evidence(again, func(ref record.NormalRef) bool { return ref.Stream.Epoch != 7 })); err != nil || want.baseline != r.baseline {
		t.Fatalf("another history than without the open grant: %v", err)
	}
	// The first authority alone, as the recovery had it that decided, but without W's disk.
	alone := before(w.evidence(again, all), again.Predecessors)
	alone.Journals = slices.Clone(alone.Journals)
	for i, j := range alone.Journals {
		alone.Journals[i].Frames = slices.DeleteFunc(slices.Clone(j.Frames), func(raw []byte) bool { return w.decoded(raw).ref.Stream.Epoch != 7 })
	}
	alone.Equivalents = slices.DeleteFunc(slices.Clone(alone.Equivalents), func(e Equivalent) bool { return e.Authority != alone.Witnesses[0].Authority })
	if _, err := Recover(alone); !errors.Is(err, ErrWaiting) {
		t.Fatalf("no later grant: %v", err)
	}
}

// The proof is the choice of a grant of the later authority. A successor that was installed and
// has only issued one does not settle the slot.
func TestReviewF2AnOpenLaterGrantDecidesNothing(t *testing.T) {
	t.Parallel()
	for _, chosen := range []bool{false, true} {
		w := newSyncWorld(scenarios[0].begin(t))
		for w.seq.serial < 9 {
			if !w.go1() {
				t.Fatal("too short")
			}
		}
		w.open()
		w.crash(w.lb)
		w.successor(w.evidence(w.input(w.next(w.la, w.lb)), all))
		for first := w.open(); chosen && !w.chosen(first); {
			if !w.go1() {
				t.Fatal("not chosen")
			}
		}
		in := w.input(w.next(w.la, w.lb)) // a planned change: every copy of the second authority is there
		in.Journals = slices.DeleteFunc(slices.Clone(in.Journals), func(j Journal) bool { return j.Node == w.lw.Node })
		in = w.evidence(in, all)
		if _, err := Recover(in); chosen && err != nil || !chosen && !errors.Is(err, ErrWaiting) {
			t.Errorf("chosen %v: %v", chosen, err)
		}
	}
}

// A's node is gone with its disk; B has the copy of A's own journal. W lost its end. Nobody has the
// ledger. Recover does not wait for it, and says so by name each time.
func TestReviewF2ALostLedgerIsReported(t *testing.T) {
	t.Parallel()
	w, rid, _ := answered(t, 0)
	w.crash(w.la)
	w.gone[w.la.Node] = true
	base := w.input(w.next(w.lb, w.lc))
	whole := journalOf(t, base, w.lw.Node).Frames
	kept, silent, refused, first := 0, 0, 0, 0
	for lost := 0; lost < len(whole); lost++ {
		journalOf(t, base, w.lw.Node).Frames = whole[:len(whole)-lost]
		r, err := Recover(w.evidence(base, all))
		if hash, _ := record.NormalAuthorityHash(w.a); err == nil && !slices.Equal(r.Unledgered(), []record.Hash{hash}) {
			t.Fatalf("%d frames lost: no word of the ledger", lost)
		}
		switch {
		case err != nil:
			refused++
		case hasCommit(r, rid):
			kept++
		default:
			if silent++; first == 0 {
				first = lost
			}
		}
	}
	t.Logf("%d keep the commit, %d refused, %d without it and without an error, from %d lost frames on", kept, refused, silent, first)
	if kept == 0 || silent == 0 {
		t.Fatal("the lengths do not reach both")
	}
}

// The author's open point, three frames lost: what is missing is the last slot only, the result. The
// decision is there, so the commit is in the history as an open one, and the successor publishes it
// and answers COMMITTED again with the same object. The cuts and certificates in the answer are
// those of the new authority.
func TestReviewF2ThreeLostFramesDoNotLoseTheCommit(t *testing.T) {
	t.Parallel()
	for scenario := range 2 {
		for lost := 1; lost < 5; lost++ {
			w, rid, o := answered(t, scenario)
			node := o.Node
			w.crash(w.la)
			w.crash(w.lb)
			base := w.input(w.next(w.la, w.lb))
			for _, l := range w.nodes() {
				if log := w.logs[l]; l.Node == node {
					log.durable = log.durable[:len(log.durable)-lost]
					journalOf(t, base, node).Frames = log.durable
				}
			}
			in := w.evidence(base, func(record.NormalRef) bool { return false })
			r, err := Recover(in)
			if err != nil || keeps(r, rid) != hasOutcome(r, rid) || !hasCommit(r, rid) {
				t.Fatalf("scenario %d, %d lost: %v", scenario, lost, err)
			}
			if err := w.install(in.Successor, r); err != nil {
				t.Fatal(err)
			}
			before := w.told[rid]
			delete(w.told, rid) // the reference of the result is a frame of the new authority
			w.then = nil
			w.end()
			if !slices.Contains(w.planner.visible, rid) {
				t.Fatalf("scenario %d, %d lost: not visible", scenario, lost)
			}
			w.submit(w.lc, 2)
			w.end()
			after := w.told[rid]
			if after.State != before.State || after.Outcome == nil || after.Outcome.Outcome != before.Outcome.Outcome || after.Outcome.Code != before.Outcome.Code || !reflect.DeepEqual(after.Outcome.Source, before.Outcome.Source) {
				t.Fatalf("scenario %d, %d lost: answered %+v, then %+v", scenario, lost, *before.Outcome, after.Outcome)
			}
		}
	}
}
