package survey

import (
	"crypto/sha256"
	"errors"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// returns starts node n again, and A admits it: the next launch goes on in the journal of the one before it, behind its report
// (docs/design/Lab-mount.md, "Again"). If the last write is one of n's with a fragment and no choice, it ends without effect.
func (h *history) returns(n int) {
	h.t.Helper()
	old, d := h.lives[n], &h.nodes[n]
	next := record.Launch{Node: old.Node, Incarnation: record.UUID{0x80, byte(len(h.over) + 1), byte(n)}}
	report := record.LifetimeReport{Authority: h.hash, Old: old, Successor: next, Attempt: uid(0x71), VerifiedThrough: uint64(len(d.journal)), Exclusion: sha256.Sum256([]byte("exclusion"))}
	if k := len(d.journal); k > 0 {
		report.Last = &d.journal[k-1].ref
	}
	seal := record.LifetimeSeal{Authority: h.hash, Old: old, Successor: next, Attempt: report.Attempt, State: 2, IssuedThrough: uint64(len(h.writes)), Exclusion: report.Exclusion}
	var open *write
	if k := len(h.writes); k > 0 && h.writes[k-1].origin == n && h.writes[k-1].choice == 0 {
		open = h.writes[k-1]
		report.Fragments = []record.NormalRef{*report.Last}
		seal.Grants, seal.Unresolved = []record.NormalRef{open.grant.ref}, []record.NormalRef{open.grant.ref}
	}
	h.lives[n], h.over = next, append(h.over, old)
	said := h.put(n, report, frame{})
	h.sync(n)
	seal.Reports = []record.NormalRef{said.ref}
	h.put(nA, seal, frame{proves: proof(n, said.ref.Sequence)})
	h.sync(nA)
	if open == nil {
		return
	}
	g, err := record.DecodeNormal(open.grant.raw)
	if err != nil {
		h.t.Fatal(err)
	}
	grant := g.Payload.(record.NormalGrant)
	open.commit = false
	h.decides(open, grant, report.Fragments[0], record.NormalRef{}, 5, func(phase uint8, target record.NormalRef, through uint64) frame {
		return h.put(nA, record.MemoryAcceptance{Grant: open.grant.ref, Slot: grant.Slot, Origin: streamOf(n), Recipient: launchOf(nA), Phase: phase, Target: target, DurableThrough: through,
			Dependencies: []record.NormalRef{target}}, frame{proves: proof(n, through)})
	})
}

// runWithReturns is a random history in which C and O come back between their writes, with and without an open one.
func (h *history) runWithReturns() (own int) {
	for i, n := 0, 4+h.r.IntN(6); i < n; i++ {
		origin, steps := h.r.IntN(nodes), 5
		if h.r.IntN(2) == 0 {
			origin = nC
		}
		back := origin >= nC && h.r.IntN(3) == 0
		if back && h.r.IntN(2) == 0 {
			steps = 2
		} else if i == n-1 && !back {
			steps = 1 + h.r.IntN(5)
		}
		if h.write(origin, h.r.IntN(5) > 0, steps); steps == 5 && h.lives[origin] != launchOf(origin) {
			own++
		}
		if back {
			for range 1 + h.r.IntN(2) {
				h.returns(origin)
			}
		}
		for range h.r.IntN(5) {
			if from, to := h.r.IntN(nodes), h.r.IntN(nC+1); from != to {
				h.copyTo(from, to, h.r.IntN(2) == 0)
			}
		}
	}
	return own
}

// An origin that came back has several launches in one journal. The survey selects what happened with all of them: the writes of
// each launch, and no effect for the one that the next launch ended. So it does without the disk of A, seal or no seal.
func TestSeveralLaunchesInOneJournal(t *testing.T) {
	t.Parallel()
	own, declined := 0, 0
	for seed := range uint64(seeds) {
		h := newHistory(t, seed)
		own += h.runWithReturns()
		h.crash()
		d, err := decides(t, h.attempt(), h.reports())
		if err != nil || !d.Ready() {
			t.Fatalf("seed %d: %v %+v", seed, err, d.Blocks)
		}
		for _, s := range d.Cut {
			w := h.writes[s.Serial-1]
			if want := w.choice > 0 && w.commit; (s.Outcome == selection.OutcomeCommit) != want {
				t.Fatalf("seed %d: slot %d is %+v, want commit %v", seed, s.Serial, s, want)
			}
			if w.choice > 0 && h.nodes[w.origin].journal[w.choice-1].ref.Creator != grantedTo(t, w) {
				declined++
			}
		}
		h.judge()
		if why := h.lost(d); why != "" {
			t.Fatalf("seed %d: %s", seed, why)
		}
		w := &lostWorld{history: h, bLives: true}
		w.accepted = slices.ContainsFunc(h.writes, func(x *write) bool { return x.origin == nA })
		h.nodes[nA] = node{}
		h.judge()
		a, reports := w.without()
		if d, err = decides(t, a, reports); err != nil || !d.Ready() && !w.accepted {
			t.Fatalf("seed %d, without A: %v %+v", seed, err, d.Blocks)
		}
		if why := h.lost(d); why != "" {
			t.Fatalf("seed %d, without A: %s", seed, why)
		}
	}
	if own < seeds || declined < seeds/5 {
		t.Fatalf("only %d writes of a later launch, and %d that it ended for the one before", own, declined)
	}
}

func grantedTo(t *testing.T, w *write) record.Launch {
	t.Helper()
	g, err := record.DecodeNormal(w.grant.raw)
	if err != nil {
		t.Fatal(err)
	}
	return g.Payload.(record.NormalGrant).OriginLaunch
}

// A journal in which the launches are not in one order, each behind its report, is refused by the name of the launch, on the
// disk of its own node and as a copy.
func TestAJournalWithTwoWriters(t *testing.T) {
	first, second, third := launchOf(nC), record.Launch{Node: launchOf(nC).Node, Incarnation: record.UUID{0x80, 1, nC}}, record.Launch{Node: launchOf(nC).Node, Incarnation: record.UUID{0x80, 2, nC}}
	isReport := func(f frame) bool { return f.ref.Kind == record.NormalLifetimeReportKind }
	for name, x := range map[string]struct {
		change func(h *history, j []frame) []frame
		want   string // empty: it is taken
	}{
		"as they wrote it": {func(_ *history, j []frame) []frame { return j }, ""},
		"without the first report": {func(h *history, j []frame) []frame {
			i := slices.IndexFunc(j, isReport)
			return h.again(slices.Delete(j, i, i+1), nil)
		}, "launch " + second.Incarnation.String() + " goes on behind launch " + first.Incarnation.String()},
		"the first launch writes again": {func(h *history, j []frame) []frame {
			return h.again(append(j, j[0]), nil)
		}, "launch " + first.Incarnation.String() + " goes on behind launch " + third.Incarnation.String()},
		"the report is about another launch": {func(h *history, j []frame) []frame {
			return h.again(j, func(p *record.LifetimeReport) { p.Old.Incarnation = uid(0x66) })
		}, "goes on behind launch " + first.Incarnation.String()},
		"the report is of another authority": {func(h *history, j []frame) []frame {
			return h.again(j, func(p *record.LifetimeReport) { p.Authority = sha256.Sum256([]byte("x")) })
		}, "goes on behind launch " + first.Incarnation.String()},
		"a report that brings the first launch back": {func(h *history, j []frame) []frame {
			h.lives[nC] = first
			last := j[len(j)-1].ref
			h.nodes[nC].journal = j
			h.put(nC, record.LifetimeReport{Authority: h.hash, Old: third, Successor: first, Attempt: uid(0x71), VerifiedThrough: last.Sequence, Last: &last}, frame{})
			h.lives[nC] = third
			return h.nodes[nC].journal
		}, "launch " + first.Incarnation.String() + " comes back behind launch " + third.Incarnation.String()},
	} {
		h := newHistory(t, 3)
		h.write(nC, true, 5)
		h.returns(nC)
		h.write(nC, true, 5)
		h.returns(nC)
		h.write(nC, true, 5)
		h.nodes[nC].journal = x.change(h, slices.Clone(h.nodes[nC].journal))
		h.sync(nC)
		for len(h.nodes[nB].copies[nC]) < h.nodes[nC].synced {
			h.copyTo(nC, nB, false)
		}
		for _, n := range []int{nC, nB} {
			r, err := Seal(h.auth, h.promise(), h.disk(n))
			if err != nil {
				t.Fatal(name, err)
			}
			if got := r.Disk.Unread; (got == "") != (x.want == "") || !strings.Contains(got, x.want) {
				t.Errorf("%s, at node %d: %q", name, n, got)
			}
		}
	}
}

// again numbers the frames of C's journal anew, with other reports.
func (h *history) again(frames []frame, change func(*record.LifetimeReport)) []frame {
	h.t.Helper()
	for i, f := range frames {
		r, err := record.DecodeNormal(f.raw)
		if err == nil {
			r.Sequence = uint64(i + 1)
			if p, ok := r.Payload.(record.LifetimeReport); ok {
				p.VerifiedThrough = uint64(i)
				last := frames[i-1].ref
				p.Last, p.Fragments = &last, nil
				if change != nil {
					change(&p)
				}
				r.Payload = p
			}
			f.raw, err = record.EncodeNormal(r)
		}
		ref, rerr := record.NormalReference(f.raw)
		if err = errors.Join(err, rerr); err != nil {
			h.t.Fatal(err)
		}
		frames[i] = frame{raw: f.raw, ref: ref, proves: f.proves, selected: f.selected}
	}
	return frames
}
