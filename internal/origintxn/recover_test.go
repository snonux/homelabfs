package origintxn

import (
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// decided returns a world crashed right after request 2's COMMIT decision
// became durable at the origin and before anyone else learnt of it.
func decided(t testing.TB, c scenario) *world {
	w := c.begin(t)
	rid := record.RequestID{Session: w.session, Number: 2}
	for {
		if _, ok := w.decision(rid, record.TxnCommit); ok {
			break
		}
		if !w.move() {
			t.Fatal("no decision")
		}
	}
	return w
}

func (w *world) outcome(t testing.TB, number uint64) record.TxnOutcome {
	t.Helper()
	p, ok := w.seq.Progress(record.RequestID{Session: w.session, Number: number})
	if !ok || p.Reply.Outcome == nil {
		t.Fatalf("request %d has no outcome", number)
	}
	return *p.Reply.Outcome
}

// A takeover changes no membership, so its successor has the registry revision of the authority before. The epoch alone goes up.
func TestASuccessorKeepsTheRegistryRevision(t *testing.T) {
	for _, r := range []struct {
		revision, epochs uint64
		follows          bool
	}{{5, 1, true}, {6, 1, true}, {4, 1, false}, {5, 0, false}, {6, 0, false}} {
		a := record.NormalAuthority{Volumes: []record.NormalVolume{{Volume: id(9), Epoch: 1}, {Volume: id(10), Epoch: 3}}}
		b := a
		a.RegistryRevision, b.RegistryRevision = 5, r.revision
		b.Volumes = slices.Clone(a.Volumes)
		for i := range b.Volumes {
			b.Volumes[i].Epoch += r.epochs
		}
		if err := succeeds(a, b); (err == nil) != r.follows || err != nil && !errors.Is(err, ErrContradiction) {
			t.Errorf("%+v: %v", r, err)
		}
	}
}

// Missing evidence waits, conflicting evidence quarantines, and neither ever
// decides anything.
func TestRecoverRefusesIncompleteOrConflictingEvidence(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		edit func(t *testing.T, w *world, in *RecoverInput)
		want error
	}{
		{"an admitted origin without a journal", func(_ *testing.T, w *world, in *RecoverInput) {
			in.Journals = slices.DeleteFunc(in.Journals, func(j Journal) bool { return j.Node == w.lc.Node })
		}, ErrWaiting},
		{"the deciding origin without a journal", func(_ *testing.T, w *world, in *RecoverInput) {
			in.Journals = slices.DeleteFunc(in.Journals, func(j Journal) bool { return j.Node == w.lw.Node })
		}, ErrWaiting},
		{"a hole in the journal", func(_ *testing.T, w *world, in *RecoverInput) {
			for i, j := range in.Journals {
				if j.Node == w.lw.Node {
					in.Journals[i].Frames = slices.Concat(j.Frames[:6], j.Frames[9:])
				}
			}
		}, ErrWaiting},
		{"a choice without its fragment", func(_ *testing.T, w *world, in *RecoverInput) {
			for i, j := range in.Journals {
				if j.Node == w.lw.Node {
					n := len(j.Frames)
					in.Journals[i].Frames = slices.Concat(j.Frames[:n-2], j.Frames[n-1:])
				}
			}
		}, ErrWaiting},
		{"an unlisted authority", func(_ *testing.T, _ *world, in *RecoverInput) { in.Predecessors = nil }, ErrContradiction},
		{"another first baseline", func(_ *testing.T, _ *world, in *RecoverInput) { in.Baseline[0]++ }, ErrContradiction},
		{"two journals of one node", func(_ *testing.T, _ *world, in *RecoverInput) { in.Journals = append(in.Journals, in.Journals[0]) }, ErrContradiction},
		{"a journal under another node's name", func(_ *testing.T, w *world, in *RecoverInput) {
			for i := range in.Journals {
				switch in.Journals[i].Node {
				case w.lw.Node:
					in.Journals[i].Node = w.lc.Node
				case w.lc.Node:
					in.Journals[i].Node = w.lw.Node
				}
			}
		}, ErrContradiction},
		{"a successor with an old epoch", func(_ *testing.T, w *world, in *RecoverInput) {
			in.Successor.Volumes = slices.Clone(in.Successor.Volumes)
			in.Successor.Volumes[1].Epoch = w.a.Volumes[1].Epoch
		}, ErrContradiction},
		{"a successor with an old registry revision", func(_ *testing.T, w *world, in *RecoverInput) {
			in.Successor.RegistryRevision = w.a.RegistryRevision - 1
		}, ErrContradiction},
		{"another closure", func(_ *testing.T, _ *world, in *RecoverInput) { in.Successor.Closure = id(0x5e) }, ErrContradiction},
		{"a damaged frame", func(_ *testing.T, _ *world, in *RecoverInput) {
			for i := range in.Journals {
				if len(in.Journals[i].Frames) > 0 {
					in.Journals[i].Frames = slices.Clone(in.Journals[i].Frames)
					in.Journals[i].Frames[0] = in.Journals[i].Frames[0][:40]
				}
			}
		}, ErrContradiction},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := decided(t, scenarios[0])
			in := w.input(w.next(w.crash(w.la), w.lb))
			if _, err := Recover(in); err != nil {
				t.Fatalf("the unedited evidence: %v", err)
			}
			c.edit(t, w, &in)
			if r, err := Recover(in); !errors.Is(err, c.want) || r != nil && len(r.Operations()) != 0 && err == nil {
				t.Fatalf("%v, want %v", err, c.want)
			}
		})
	}
}

// A disk that lost a decision after a successor had already adopted it: the
// successor's chain names the history it rests on, so the loss is seen.
func TestRecoverFindsAnOlderHistoryThatChanged(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		drop int // frames of the old chain lost at its origin: the decision
	}{{"rolled back", 2}, {"unchanged", 0}} {
		t.Run(c.name, func(t *testing.T) {
			w := decided(t, scenarios[0])
			w.crash(w.la)
			if err := w.recover(w.la, w.lb); err != nil {
				t.Fatal(err)
			}
			w.advance(20) // some adopted records are protected again
			log := w.logs[w.lw]
			log.durable = log.durable[:len(log.durable)-c.drop]
			w.crash(w.la)
			err := w.recover(w.la, w.lb)
			if c.drop == 0 {
				if err != nil {
					t.Fatal(err)
				}
				w.finish(t)
				if o := w.outcome(t, 2); o.Outcome != record.TxnCommitted {
					t.Fatalf("%+v", o)
				}
			} else if !errors.Is(err, ErrContradiction) {
				t.Fatalf("%v, want a contradiction", err)
			}
		})
	}
}

// Two authorities that decided differently cannot both be right. The older
// journal is shown to the first successor without its decision, and complete
// to the second one.
func TestRecoverQuarantinesASecondDifferentDecision(t *testing.T) {
	w := decided(t, scenarios[0])
	w.crash(w.la)
	log := w.logs[w.lw]
	whole := log.durable
	log.durable = whole[:len(whole)-2]
	if err := w.recover(w.la, w.lb); err != nil {
		t.Fatal(err)
	}
	w.settle()
	if o := w.outcome(t, 2); o.Outcome != record.TxnAborted {
		t.Fatalf("%+v", o)
	}
	log.durable = whole
	w.crash(w.la)
	if err := w.recover(w.la, w.lb); !errors.Is(err, ErrContradiction) {
		t.Fatalf("%v, want a contradiction", err)
	}
}

// A dies for good and its journal with it. B holds a copy of everything A
// could have selected of its own requests, and takes over from that.
func TestTakeoverFromTheMemoryHolderWhenTheOwnersDiskIsGone(t *testing.T) {
	t.Parallel()
	c := scenarios[1] // through A itself
	probe := c.begin(t)
	for _, at := range probe.states(probe.known) {
		w := c.begin(t)
		w.advance(at)
		w.gone[w.la.Node] = true
		told := len(w.told)
		w.crash(w.la)
		if err := w.recover(w.lb, w.lc); err != nil {
			t.Fatalf("message %d: %v", at, err)
		}
		w.settle()
		if w.seq.Resuming() || len(w.told) < told {
			t.Fatalf("message %d: not resumed", at)
		}
		w.finish(t) // compares every answer given before the loss
		// B dies too; the copy it took over from was kept.
		w.crash(w.lb)
		if err := w.recover(w.lc, w.lb); err != nil {
			t.Fatalf("message %d, again: %v", at, err)
		}
		w.finish(t)
	}
	// Without the copy, or with a holder that lost its RAM, nothing recovers.
	w := decided(t, c)
	w.gone[w.la.Node] = true
	w.mem[w.lb].Lose()
	w.crash(w.la)
	if err := w.recover(w.lb, w.lc); !errors.Is(err, ErrWaiting) {
		t.Fatalf("%v, want waiting", err)
	}
}

// The lost disk comes back with a choice nobody had accepted. The history
// went on without it, so it must not be read as part of it.
func TestAReturningDiskWithAnUnknownChoiceIsQuarantined(t *testing.T) {
	w := decided(t, scenarios[1])
	w.gone[w.la.Node] = true
	w.crash(w.la)
	if err := w.recover(w.lb, w.lc); err != nil {
		t.Fatal(err)
	}
	w.settle()
	if o := w.outcome(t, 2); o.Outcome != record.TxnAborted || o.Code != uint16(fsapi.AuthorityUnavailable) {
		t.Fatalf("%+v", o)
	}
	w.gone, w.equiv = map[record.UUID]bool{}, nil
	w.crash(w.lb)
	if err := w.recover(w.lb, w.lc); !errors.Is(err, ErrContradiction) {
		t.Fatalf("%v, want a contradiction", err)
	}
}

// Once sealed, neither role takes part in the old authority any more, so the
// evidence read from them stays complete.
func TestSealedRolesRefuseTheirOldAuthority(t *testing.T) {
	w := scenarios[0].begin(t)
	w.advance(40)
	hash, err := record.NormalAuthorityHash(w.a)
	if err != nil {
		t.Fatal(err)
	}
	w.org[w.lw].Seal(hash)
	if _, err := w.mem[w.la].Seal(); err != nil {
		t.Fatal(err)
	}
	before := w.known()
	w.settle()
	if w.known() != before || len(w.stale) == 0 {
		t.Fatalf("the sealed roles went on: %d, %d refusals", w.known()-before, len(w.stale))
	}
	for _, err := range w.stale {
		if !errors.Is(err, ErrSealed) {
			t.Fatal(err)
		}
	}
}

func TestSuccessorTakesOnlyItsOwnHistory(t *testing.T) {
	w := decided(t, scenarios[0])
	w.crash(w.la)
	next := w.next(w.la, w.lb)
	r, err := Recover(w.input(next))
	if err != nil {
		t.Fatal(err)
	}
	other := next
	other.ManifestVersion++
	w.a = next
	cfg := Config{Authority: other, Streams: w.org[w.la].streams, Journals: w.journals, Planner: w.planner, Domains: w.domains}
	w.alone(&cfg, r.generation)
	if _, err := NewSuccessor(cfg, r); !errors.Is(err, ErrRole) {
		t.Fatalf("another authority: %v", err)
	}
	if _, err := NewSuccessor(cfg, nil); err == nil {
		t.Fatal("no history")
	}
	cfg.Authority, cfg.Planner = next, struct{ Planner }{w.planner}
	if _, err := NewSuccessor(cfg, r); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("a planner that cannot adopt: %v", err)
	}
}

// Every adopted record is issued in a term above all earlier ones, also when
// the first successor did not get far, and with the same operation.
func TestAdoptedRecordsRiseInTerm(t *testing.T) {
	t.Parallel()
	w := decided(t, scenarios[0])
	rid := record.RequestID{Session: w.session, Number: 2}
	for want := uint64(2); want <= 4; want++ {
		w.crash(w.la)
		if err := w.recover(w.la, w.lb); err != nil {
			t.Fatal(err)
		}
		found := false
		for i := 0; !found && w.move(); i++ {
			_, frames, err := w.seq.Graph()
			if err != nil {
				t.Fatal(err)
			}
			for _, raw := range frames {
				d, err := decode(raw)
				if err != nil {
					t.Fatal(err)
				}
				if b, ok := d.rec.Payload.(record.TxnBegin); ok {
					if b.Term != want || d.rec.Operation != w.requests[2].Operation {
						t.Fatalf("term %d, want %d", b.Term, want)
					}
					found = true
				}
			}
		}
		if !found {
			t.Fatal("no begin")
		}
		for !w.begun(rid, want) { // until the next crash can see the term
			if !w.move() {
				t.Fatal("the begin never became durable")
			}
		}
		if w.seq.Cancel(rid) {
			t.Fatal("an adopted COMMIT was cancelled")
		}
	}
	w.finish(t)
	if o := w.outcome(t, 2); o.Outcome != record.TxnCommitted {
		t.Fatalf("%+v", o)
	}
}

func (w *world) begun(rid record.RequestID, term uint64) bool {
	for _, log := range w.logs {
		for _, raw := range log.durable {
			d, err := decode(raw)
			if err != nil {
				w.t.Fatal(err)
			}
			if f, ok := d.rec.Payload.(record.OriginFragment); ok {
				if g, err := decodeGrant(f.GrantBytes); err == nil {
					if b, ok := g.rec.Payload.(record.TxnBegin); ok && b.ID.Request == rid && b.Term == term {
						return true
					}
				}
			}
		}
	}
	return false
}

// A memory holder that sealed its RAM accepts nothing more, although the
// origin goes on: what it handed out as evidence stays complete.
func TestASealedMemoryHolderAloneStopsTheChain(t *testing.T) {
	w := scenarios[0].begin(t)
	w.advance(40)
	before, err := w.mem[w.la].Seal()
	if err != nil {
		t.Fatal(err)
	}
	w.settle()
	if len(w.stale) == 0 {
		t.Fatal("nothing was refused")
	}
	for _, err := range w.stale {
		if !errors.Is(err, ErrSealed) {
			t.Fatal(err)
		}
	}
	after, err := w.mem[w.la].Seal()
	if err != nil || len(after) != len(before) {
		t.Fatalf("%d frames became %d: %v", len(before), len(after), err)
	}
}

// The baseline chain already refuses a history in which two authorities
// decided differently. The fold does not rely on it: a second decision must
// equal the first in outcome, code and redo.
func TestFoldRefusesASecondDifferentDecision(t *testing.T) {
	t.Parallel()
	for name, edit := range map[string]func(*RecoveredTransaction){
		"the same":        func(*RecoveredTransaction) {},
		"another outcome": func(r *RecoveredTransaction) { r.Commit = false },
		"another code":    func(r *RecoveredTransaction) { r.Code++ },
		"another redo": func(r *RecoveredTransaction) {
			for volume := range r.Plan.Redo {
				r.Plan.Redo[volume] = record.Redo{}
			}
		},
		"another participant": func(r *RecoveredTransaction) { r.Plan.Redo[id(0x5d)] = record.Redo{} },
	} {
		t.Run(name, func(t *testing.T) {
			w := decided(t, scenarios[0])
			in := w.input(w.next(w.crash(w.la), w.lb))
			chains, _, err := readLineages(in)
			if err != nil || len(chains) != 1 {
				t.Fatal(err)
			}
			if err := chains[0].resolve(in, in.Baseline); err != nil {
				t.Fatal(err)
			}
			r := &Recovered{frames: map[record.NormalRef][]byte{}}
			if err := r.fold(chains[0]); err != nil {
				t.Fatal(err)
			}
			last := r.transactions[len(r.transactions)-1]
			if last.Action != selection.TxnResume || !last.Commit || len(last.Plan.Redo) == 0 {
				t.Fatalf("%+v", last)
			}
			edit(last)
			for _, v := range chains[0].verdicts {
				if v.ID.Request != last.ID.Request {
					continue
				}
				if err := r.transaction(chains[0], v); (name == "the same") != (err == nil) || err != nil && !errors.Is(err, ErrContradiction) {
					t.Fatal(err)
				}
			}
		})
	}
}
