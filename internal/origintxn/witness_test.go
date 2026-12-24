package origintxn

import (
	"errors"
	"maps"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// witness is what the sealed disks of w's nodes say of authority a. ledger has the frames of
// A's own chain that A had synced; nil for a node whose disk is gone.
func (w *world) witness(a record.NormalAuthority, ledger map[record.NormalRef][]byte) []Witness {
	w.t.Helper()
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		w.t.Fatal(err)
	}
	var out []Witness
	for _, l := range w.nodes() {
		if w.gone[l.Node] {
			continue
		}
		x := Witness{Authority: hash, Disk: selection.Disk{Node: l.Node}}
		add := func(raw []byte) decoded {
			d := w.decoded(raw)
			if d.ref.Stream.Epoch != a.Volumes[0].Epoch {
				return d
			}
			i := slices.IndexFunc(x.Disk.Ends, func(e selection.End) bool { return e.Stream == d.ref.Stream })
			if i < 0 {
				i = len(x.Disk.Ends)
				x.Disk.Ends = append(x.Disk.Ends, selection.End{Stream: d.ref.Stream, First: 1, Frames: map[uint64]record.NormalRef{}})
			}
			e := &x.Disk.Ends[i]
			e.Through, e.Frames[d.ref.Sequence] = max(e.Through, d.ref.Sequence), d.ref
			return d
		}
		for _, raw := range w.logs[l].durable {
			add(raw)
		}
		if l.Node == a.Sequencer.Node {
			for _, raw := range ledger {
				d := add(raw)
				if p, ok := d.rec.Payload.(record.SlotSelection); ok {
					x.Disk.Statements = append(x.Disk.Statements, selection.Statement{Stream: p.Choice.Stream, Through: p.Choice.Sequence, Frame: &p.Choice})
					x.Disk.Selected = max(x.Disk.Selected, p.Slot.Serial)
				} else if grantKind(d.ref.Kind) {
					x.Ledger = append(x.Ledger, raw)
				}
			}
		}
		out = append(out, x)
	}
	return out
}

// chain is A's own frames of the present authority: grants and selections.
func (w *world) chain() map[record.NormalRef][]byte {
	out := map[record.NormalRef][]byte{}
	for ref, raw := range w.seq.frames {
		if ref.Creator == w.a.Sequencer && (grantKind(ref.Kind) || ref.Kind == record.NormalSelectionKind) {
			out[ref] = raw
		}
	}
	return out
}

func grantKind(kind uint16) bool { return kind == record.NormalGrantKind || phaseKind(kind) }

// answeredThenCut is the case of the independent review of ad5 T4: a client has the answer
// COMMITTED, then the origin's disk loses its last frames and the memory of A and B is
// gone. false: the scenario has no such case.
func answeredThenCut(t *testing.T, scenario, lost int) (*world, record.RequestID, bool) {
	t.Helper()
	w := decided(t, scenarios[scenario])
	rid := record.RequestID{Session: w.session, Number: 2}
	for w.told[rid].State != Committed && w.move() {
	}
	log := w.logs[w.lw]
	if scenario == 1 {
		log = w.logs[w.la]
	}
	if w.told[rid].State != Committed || lost >= len(log.durable) {
		return nil, rid, false
	}
	w.crash(w.la)
	w.crash(w.lb)
	log.durable = log.durable[:len(log.durable)-lost]
	return w, rid, true
}

func keeps(r *Recovered, rid record.RequestID) bool {
	return slices.ContainsFunc(r.Visible(), func(x RecoveredTransaction) bool { return x.ID.Request == rid })
}

// Without the other disks nobody can tell the short journal from a whole one: it waits,
// also where the lost end took the grant with it. With them it is a contradiction, as A's
// ledger names what is gone.
func TestAnsweredTransactionIsNeverLostSilently(t *testing.T) {
	t.Parallel()
	cases := 0
	for scenario := range 2 {
		for _, lost := range []int{1, 2, 3, 4, 18, 24, 30} { // from 18 on the decision is gone as well
			w, rid, ok := answeredThenCut(t, scenario, lost)
			if !ok {
				continue
			}
			cases++
			in := w.input(w.next(w.la, w.lb))
			if r, err := Recover(in); err == nil && !keeps(r, rid) {
				t.Errorf("scenario %d, %d frames lost: request 2 was answered and is not in the history", scenario, lost)
			} else if !errors.Is(err, ErrContradiction) && lost > 1 {
				t.Errorf("scenario %d, %d frames lost: %v, want a contradiction", scenario, lost, err)
			}
			in.Witnesses = nil
			if _, err := Recover(in); !errors.Is(err, ErrWaiting) {
				t.Errorf("scenario %d, %d frames lost, no other disk: %v, want waiting", scenario, lost, err)
			}
		}
	}
	if cases < 14 {
		t.Fatalf("only %d cases", cases)
	}
}

// A had synced only the beginning of its ledger, which the protocol allows at any time. Three
// lost frames are the result only: whatever the ledger's length, the commit is in the history as
// an open one, or recovery refuses. With the decision lost too, the commit may be missing only
// where nothing on any disk names what the origin lost.
func TestPartOfTheLedgerStillShowsTheLoss(t *testing.T) {
	t.Parallel()
	for _, lost := range []int{3, 24} {
		w, rid, ok := answeredThenCut(t, 0, lost)
		if !ok {
			t.Fatal("no such case")
		}
		whole := w.chain()
		var highest uint64
		for ref := range whole {
			highest = max(highest, ref.Sequence)
		}
		in := w.input(w.next(w.la, w.lb))
		end := map[record.OriginStream]uint64{}
		for _, raw := range w.logs[w.lw].durable {
			ref := w.decoded(raw).ref
			end[ref.Stream] = max(end[ref.Stream], ref.Sequence)
		}
		gone, open, refused := 0, 0, 0
		for synced := uint64(0); synced <= highest; synced++ {
			part := map[record.NormalRef][]byte{}
			for ref, raw := range whole {
				if ref.Sequence <= synced {
					part[ref] = raw
				}
			}
			in.Witnesses = w.witness(w.a, part)
			r, err := Recover(in)
			switch {
			case err != nil:
				refused++
				continue
			case hasCommit(r, rid):
				open++
				continue
			}
			gone++
			for _, x := range in.Witnesses {
				for _, st := range x.Disk.Statements {
					if st.Stream.Origin == w.lw.Node && st.Through > end[st.Stream] {
						t.Fatalf("%d frames of the ledger: frame %d is named and the loss is not seen", synced, st.Through)
					}
				}
			}
		}
		t.Logf("%d frames lost, %d lengths of the ledger: %d refused, %d with the commit, %d without it and without any trace", lost, highest+1, refused, open, gone)
		if refused == 0 || lost == 3 && gone != 0 || lost == 24 && (gone == 0 || open != 0) {
			t.Fatal("not what these losses can do")
		}
	}
}

// Each disk is needed, each mark and each unread part waits, for a grant without a choice
// as for a history that has none.
func TestRecoverNeedsEveryDisk(t *testing.T) {
	t.Parallel()
	w := decided(t, scenarios[0])
	w.crash(w.la)
	in := w.input(w.next(w.la, w.lb))
	if _, err := Recover(in); err != nil {
		t.Fatal(err)
	}
	for i, x := range in.Witnesses {
		less := in
		less.Witnesses = slices.Delete(slices.Clone(in.Witnesses), i, i+1)
		if _, err := Recover(less); !errors.Is(err, ErrWaiting) {
			t.Errorf("without the disk of %x: %v", x.Disk.Node[:1], err)
		}
		for name, change := range map[string]func(*Witness){
			"a mark":            func(x *Witness) { x.Disk.Mark = "an end was set aside" },
			"not read whole":    func(x *Witness) { x.Disk.Unread = "I/O error" },
			"another authority": func(x *Witness) { x.Authority[0]++ },
		} {
			less.Witnesses = slices.Clone(in.Witnesses)
			change(&less.Witnesses[i])
			want := ErrWaiting
			if name == "another authority" {
				want = ErrContradiction
			}
			if _, err := Recover(less); !errors.Is(err, want) {
				t.Errorf("%s at %x: %v", name, x.Disk.Node[:1], err)
			}
		}
	}
	twice := in
	twice.Witnesses = append(slices.Clone(in.Witnesses), in.Witnesses[0])
	if _, err := Recover(twice); !errors.Is(err, ErrContradiction) {
		t.Errorf("two disks of one node: %v", err)
	}
}

// A journal that is shorter than the disk that was sealed is not what the disk has.
func TestJournalShorterThanItsSealedDiskWaits(t *testing.T) {
	t.Parallel()
	w := ended(t, scenarios[0])
	in := w.input(w.next(w.la, w.lb))
	j := journalOf(t, in, w.lw.Node)
	j.Frames = j.Frames[:len(j.Frames)-3]
	if _, err := Recover(in); !errors.Is(err, ErrWaiting) {
		t.Fatalf("%v, want waiting", err)
	}
}

// A grant that A had on its disk and that no origin chose has no effect, but only next to
// every disk. If a node's disk is gone behind a copy, it waits.
func TestUnchosenGrantOfTheLedger(t *testing.T) {
	t.Parallel()
	staged := func() (*world, record.NormalRef) {
		w := scenarios[0].begin(t)
		for {
			w.poll()
			for ref := range w.chain() {
				g, err := decodeGrant(w.seq.frames[ref])
				if err == nil && g.header.Slot.Serial > 8 && !w.chosen(ref) {
					return w, ref
				}
			}
			if !w.move() {
				t.Fatal("no open grant")
			}
		}
	}
	w, open := staged()
	w.crash(w.la)
	in := w.input(w.next(w.la, w.lb))
	if !slices.ContainsFunc(in.Witnesses, func(x Witness) bool {
		return slices.ContainsFunc(x.Ledger, func(raw []byte) bool { ref, err := record.NormalReference(raw); return err == nil && ref == open })
	}) {
		t.Fatal("A's ledger does not have the open grant")
	}
	if r, err := Recover(in); err != nil || w.kept(r) != nil {
		t.Fatal(err)
	}
	for i := range in.Witnesses {
		if in.Witnesses[i].Disk.Node == w.a.Sequencer.Node {
			in.Witnesses[i].Ledger = append(slices.Clone(in.Witnesses[i].Ledger), []byte("no frame"))
		}
	}
	if _, err := Recover(in); !errors.Is(err, ErrContradiction) {
		t.Fatalf("a ledger that does not decode: %v", err)
	}
	// B's disk is gone; A's memory was sealed and has a copy for B.
	w, _ = staged()
	hash, err := record.NormalAuthorityHash(w.a)
	if err != nil {
		t.Fatal(err)
	}
	w.gone[w.lb.Node] = true
	holder := w.a.Sequencer
	w.crash(w.la)
	in = w.input(w.next(w.la, w.lc))
	in.Equivalents = append(slices.Clone(in.Equivalents), Equivalent{Authority: hash, Holder: holder, Missing: w.lb.Node})
	if _, err := Recover(in); !errors.Is(err, ErrWaiting) {
		t.Fatalf("a grant without a choice behind a lost disk: %v, want waiting", err)
	}
}

// chosen reports whether any durable journal has a choice for grant.
func (w *world) chosen(grant record.NormalRef) bool {
	for _, l := range w.nodes() {
		for _, raw := range w.logs[l].durable {
			if p, ok := w.decoded(raw).rec.Payload.(record.OriginChoice); ok && p.Grant == grant {
				return true
			}
		}
	}
	return false
}

// remember keeps what A had synced of the chain that ends now.
func (w *world) remember() {
	if w.ledgers == nil {
		w.ledgers = map[uint64]map[record.NormalRef][]byte{}
	}
	if _, done := w.ledgers[w.a.RegistryRevision]; !done {
		w.ledgers[w.a.RegistryRevision] = maps.Clone(w.chain())
	}
}
