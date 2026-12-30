package normalnode

import (
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/viewdigest"
)

// publishedSlot is a history whose last slot, of C's first launch, is published.
func publishedSlot(t *testing.T, v *viewWorld, slot uint64) *finishedSlot {
	h := openWrite(t, v, slot, true)
	h.selects()
	h.results(h.old)
	return h
}

// C's next launch goes on in the journal of the one before it, which left no
// write open. The second case is a result that C had saved and A publishes
// only behind the seal.
func TestReplicaTakesTheSuccessorInTheSameJournal(t *testing.T) {
	v := successorWorld(t, 7685)
	next := record.Launch{Node: v.nodes[roleC].launch.Node, Incarnation: id(201)}
	for name, build := range map[string]func() *finishedSlot{
		"nothing open": func() *finishedSlot {
			h := publishedSlot(t, v, 1)
			h.succeeds(next)
			return h
		},
		"result saved, not published": func() *finishedSlot {
			h := openWrite(t, v, 1, true)
			h.selects()
			result := h.resultOf(h.old)
			h.succeeds(next)
			h.accept(3, result)
			return h
		},
	} {
		h := build()
		h.goesOn(next, h.c.Journal)
		h.goesOn(next, h.c.Journal)
		s, err := h.replays(v)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got, err := viewdigest.Inspect(t.Context(), s, v.volume(), h.cut)
		if err != nil {
			t.Fatal(err)
		}
		if got.Digest != v.want[3] {
			t.Fatalf("%s: other files than A's", name)
		}
		closeReplicaView(t, s)
		v.unused(roleB)
	}
}

// Without exactly that proof another writer within a journal is refused.
func TestReplicaRefusesAnotherWriterInAJournal(t *testing.T) {
	v := successorWorld(t, 7686)
	next := record.Launch{Node: v.nodes[roleC].launch.Node, Incarnation: id(201)}
	other := record.Launch{Node: next.Node, Incarnation: id(211)}
	drop := func(h *finishedSlot, kind uint16) {
		for ref := range h.frames {
			if ref.Kind == kind {
				delete(h.frames, ref)
			}
		}
	}
	type change = func(*record.LifetimeReport, *record.LifetimeSeal)
	forged := func(c func(h *finishedSlot) change) func(*finishedSlot) {
		return func(h *finishedSlot) {
			h.forges(next, c(h))
			h.goesOn(next, h.c.Journal)
		}
	}
	for name, tc := range map[string]struct {
		build func(h *finishedSlot)
		want  error
		why   string
	}{
		"no seal and no report": {func(h *finishedSlot) { h.goesOn(next, h.c.Journal) }, fsapi.Invalid, "without a lifetime seal"},
		"a report without a seal": {func(h *finishedSlot) {
			r, _ := h.proves(next)
			h.hold(r.Raw)
			h.goesOn(next, h.c.Journal)
		}, fsapi.Invalid, "without a lifetime seal"},
		"seal behind the grant": {func(h *finishedSlot) {
			r, s := h.proves(next)
			h.hold(r.Raw)
			h.goesOn(next, h.c.Journal)
			h.seals(s)
		}, fsapi.Invalid, "without a lifetime seal"},
		"seal for another": {func(h *finishedSlot) {
			h.succeeds(other)
			h.goesOn(next, h.c.Journal)
		}, fsapi.Invalid, "names other launches"},
		"two seals": {func(h *finishedSlot) {
			_, first := h.proves(other)
			h.seals(first)
			h.succeeds(next)
			h.goesOn(next, h.c.Journal)
		}, fsapi.Invalid, "second lifetime seal"},
		"seal of another launch than wrote there": {forged(func(*finishedSlot) change {
			return func(_ *record.LifetimeReport, s *record.LifetimeSeal) { s.Old = other }
		}), fsapi.Invalid, "names other launches"},
		"report of another attempt": {forged(func(*finishedSlot) change {
			return func(_ *record.LifetimeReport, s *record.LifetimeSeal) { s.Attempt = id(95) }
		}), fsapi.Invalid, "differs from its seal"},
		"seal with an open grant": {forged(func(h *finishedSlot) change {
			return func(_ *record.LifetimeReport, s *record.LifetimeSeal) { s.Unresolved = []record.NormalRef{h.grant} }
		}), fsapi.Invalid, "leaves a slot open"},
		"seal past the slot": {forged(func(*finishedSlot) change {
			return func(_ *record.LifetimeReport, s *record.LifetimeSeal) { s.IssuedThrough++ }
		}), fsapi.Invalid, "leaves a slot open"},
		"report with a write that A never published": {forged(func(h *finishedSlot) change {
			return func(r *record.LifetimeReport, _ *record.LifetimeSeal) {
				stray := h.appends(h.c, h.old, h.g.Operation, record.OriginFragment{GrantBytes: h.frames[h.grant]})
				r.Fragments, r.VerifiedThrough, r.Last = append(r.Fragments, stray), stray.Sequence, &stray
			}
		}), fsapi.Invalid, "never published"},
		"report behind the successor's frames": {func(h *finishedSlot) {
			r, s := h.proves(next)
			last := h.last(h.c)
			last.Sequence += 3 // of the slot that goesOn writes
			p := r.Payload
			p.VerifiedThrough, p.Last = last.Sequence, &last
			raw, ref := reviewBootstrapEncode(t, record.NormalRecord{Stream: h.c, Sequence: last.Sequence + 1, Operation: p.Attempt, Creator: next, Payload: p})
			s.Reports = []record.NormalRef{ref}
			h.seals(s)
			h.goesOn(next, h.c.Journal)
			h.hold(raw)
		}, fsapi.Invalid, "not between the frames"},
		"the third launch without a seal": {func(h *finishedSlot) {
			h.succeeds(next)
			h.goesOn(next, h.c.Journal)
			h.goesOn(other, h.c.Journal)
		}, fsapi.Invalid, "without a lifetime seal"},
		"the first launch once more": {func(h *finishedSlot) {
			h.succeeds(next)
			h.goesOn(next, h.c.Journal)
			h.goesOn(h.old, h.c.Journal)
		}, fsapi.Stale, "inconsistent publication"},
		"the successor in two journals": {func(h *finishedSlot) {
			h.succeeds(next)
			h.goesOn(next, h.c.Journal)
			h.goesOn(next, id(99))
		}, fsapi.Stale, "inconsistent publication"},
		"report not here": {func(h *finishedSlot) {
			h.succeeds(next)
			h.goesOn(next, h.c.Journal)
			drop(h, record.NormalLifetimeReportKind)
		}, fsapi.Unavailable, "missing creator bytes"},
		"seal not here": {func(h *finishedSlot) {
			h.succeeds(next)
			h.goesOn(next, h.c.Journal)
			drop(h, record.NormalLifetimeSealKind)
		}, fsapi.Unavailable, "missing frames of A"},
	} {
		h := publishedSlot(t, v, 1)
		tc.build(h)
		h.refused(v, name, tc.want, tc.why)
	}
	h := openWrite(t, v, 1, true) // the first launch writes behind the report
	h.selects()
	h.succeeds(next)
	h.results(h.old)
	h.goesOn(next, h.c.Journal)
	h.refused(v, "report before the last frame of the first launch", fsapi.Invalid, "not between the frames")
}

func (h *finishedSlot) refused(v *viewWorld, name string, want error, why string) {
	h.t.Helper()
	s, err := h.replays(v)
	if s != nil || !errors.Is(err, want) || !strings.Contains(err.Error(), why) {
		h.t.Errorf("%s: %v; want %v (%s)", name, err, want, why)
	}
	if s != nil {
		closeReplicaView(h.t, s)
	}
}

// mapping is the entry of h's present slot in a checkpoint, result its last frame.
func (h *finishedSlot) mapping() record.SlotMapping {
	result := h.last(h.c)
	return record.SlotMapping{Serial: h.g.Slot.Serial, Selection: h.cut.Certificate, Grant: h.grant, Choice: h.choice, Fragment: h.part, Result: &result}
}

// cuts is a checkpoint of A at h's present slot, with the journals as they are now.
func (h *finishedSlot) cuts(slots ...record.SlotMapping) record.ClosureCheckpoint {
	m := record.ClosureCheckpoint{Cut: h.cut, IssuedThrough: h.cut.Slot.Serial, Slots: slots}
	for _, s := range []record.OriginStream{h.a, h.c} {
		last := h.last(s)
		m.Sources = append(m.Sources, record.SourceCut{Stream: s, Anchor: 1, Through: last.Sequence, Last: &last})
	}
	return m
}

// checksBehind checks every slot of h behind the cut of m as a restore does.
func (h *finishedSlot) checksBehind(m record.ClosureCheckpoint, retired logicalview.RetiredClaims) error {
	t := h.t
	t.Helper()
	snapshot, _, err := EmptyBaseline{Limits: storeLimits, MaxBytes: 1 << 20, Shared: true}.BaselineFor(t.Context(), h.authority)
	if err != nil {
		t.Fatal(err)
	}
	g := h.first()
	suffix, err := fsservice.GenesisSuffix(g.Baseline, h.cut, 8, h)
	if err != nil {
		t.Fatal(err)
	}
	held := fsservice.ReplicaHistory(h)
	if h.trimmed != nil {
		held = h.trimmed
	}
	check, err := fsservice.CheckReplicaPublications(m, retired, h.authority, held)
	if err != nil {
		return err
	}
	for i := range int(h.cut.Slot.Serial) {
		c, err := suffix.Next(t.Context(), i, snapshot.Image)
		if err != nil {
			t.Fatal(err)
		}
		if c.Stage.Slot.Serial > m.Cut.Slot.Serial {
			if err := check(t.Context(), storage.CopyImage(snapshot.Image), c); err != nil {
				return err
			}
		}
		if c.Evidence.NoEffect {
			continue
		}
		if snapshot, err = storage.Project(t.Context(), snapshot, c.Stage.Operations, storage.Limits{}, 1<<20); err != nil {
			t.Fatal(err)
		}
	}
	return nil
}

func (h *finishedSlot) first() record.NormalGrant {
	for _, ref := range h.streams[h.a] {
		if g, ok := reviewBootstrapRecord(h.t, h.frames, ref).Payload.(record.NormalGrant); ok {
			return g
		}
	}
	h.t.Fatal("no grant")
	return record.NormalGrant{}
}

// Checkpoints before, at and behind the change of the launch in one journal.
func TestReplicaCutsAroundTheSuccessorInTheSameJournal(t *testing.T) {
	v := successorWorld(t, 7687)
	next := record.Launch{Node: v.nodes[roleC].launch.Node, Incarnation: id(201)}
	for name, tc := range map[string]struct {
		build func(h *finishedSlot) (record.ClosureCheckpoint, logicalview.RetiredClaims)
		want  error
		why   string
	}{
		"before the seal": {func(h *finishedSlot) (record.ClosureCheckpoint, logicalview.RetiredClaims) {
			m := h.cuts(h.mapping())
			h.succeeds(next)
			h.goesOn(next, h.c.Journal)
			return m, nil
		}, nil, ""},
		"no seal behind it": {func(h *finishedSlot) (record.ClosureCheckpoint, logicalview.RetiredClaims) {
			m := h.cuts(h.mapping())
			h.goesOn(next, h.c.Journal)
			return m, nil
		}, fsapi.Invalid, "without a lifetime seal"},
		"behind the report": {func(h *finishedSlot) (record.ClosureCheckpoint, logicalview.RetiredClaims) {
			slot := h.mapping()
			h.succeeds(next)
			m := h.cuts(slot)
			h.goesOn(next, h.c.Journal)
			return m, nil
		}, nil, ""},
		"slots of both launches": {func(h *finishedSlot) (record.ClosureCheckpoint, logicalview.RetiredClaims) {
			first := h.mapping()
			h.succeeds(next)
			h.goesOn(next, h.c.Journal)
			m := h.cuts(first, h.mapping())
			h.goesOn(next, h.c.Journal)
			return m, nil
		}, nil, ""},
		"slots of the successor alone": {func(h *finishedSlot) (record.ClosureCheckpoint, logicalview.RetiredClaims) {
			h.succeeds(next)
			h.goesOn(next, h.c.Journal)
			m := h.cuts(h.mapping())
			h.goesOn(next, h.c.Journal)
			return m, nil
		}, nil, ""},
		"no slot of the journal": {func(h *finishedSlot) (record.ClosureCheckpoint, logicalview.RetiredClaims) {
			h.succeeds(next)
			h.goesOn(next, h.c.Journal)
			m := h.cuts()
			h.goesOn(next, h.c.Journal)
			return m, h.granted(h.old, next)
		}, nil, ""},
		"the first launch behind both": {func(h *finishedSlot) (record.ClosureCheckpoint, logicalview.RetiredClaims) {
			h.succeeds(next)
			h.goesOn(next, h.c.Journal)
			m := h.cuts(h.mapping())
			h.goesOn(h.old, h.c.Journal)
			return m, nil
		}, fsapi.Invalid, "without a lifetime seal"},
		"the first launch elsewhere": {func(h *finishedSlot) (record.ClosureCheckpoint, logicalview.RetiredClaims) {
			h.succeeds(next)
			h.goesOn(next, h.c.Journal)
			m, retired := h.cuts(), h.granted(h.old, next)
			h.goesOn(h.old, id(99))
			return m, retired
		}, fsapi.Stale, "inconsistent publication"},
	} {
		h := publishedSlot(t, v, 1)
		m, retired := tc.build(h)
		err := h.checksBehind(m, retired)
		if !errors.Is(err, tc.want) || err != nil && !strings.Contains(err.Error(), tc.why) {
			t.Errorf("%s: %v; want %v (%s)", name, err, tc.want, tc.why)
		}
	}
	for _, slots := range []bool{true, false} { // the successor finished a write, and goes on behind the cut
		h := openWrite(t, v, 1, true)
		h.succeeds(next)
		h.selects()
		h.results(next)
		m := h.cuts(h.mapping())
		if !slots {
			m.Slots = nil
		}
		h.goesOn(next, h.c.Journal)
		if err := h.checksBehind(m, h.granted(h.old)); err != nil {
			t.Errorf("behind a finished slot, listed %v: %v", slots, err)
		}
	}
}

// granted are the retired claims of slots that A gave to launches in C's journal.
func (h *finishedSlot) granted(launches ...record.Launch) logicalview.RetiredClaims {
	journal := h.c
	return func(visit func(logicalview.Claim) error) error {
		for _, l := range launches {
			if err := visit(logicalview.Claim{Stage: logicalview.Stage{Origin: journal, OriginLaunch: l}}); err != nil {
				return err
			}
		}
		return nil
	}
}

// trimmedHistory is a node that holds nothing of one journal before a position.
type trimmedHistory struct {
	*finishedSlot
	first record.NormalRef
}

func (h trimmedHistory) Frame(ref record.NormalRef) ([]byte, bool) {
	if ref.Stream == h.first.Stream && ref.Sequence < h.first.Sequence {
		return nil, false
	}
	return h.finishedSlot.Frame(ref)
}

func (h trimmedHistory) After(ref record.NormalRef, match func(record.NormalRecord) bool) ([]byte, bool) {
	if _, ok := h.Frame(ref); !ok && ref.Sequence != 0 {
		return nil, false
	}
	return h.finishedSlot.After(ref, func(r record.NormalRecord) bool {
		return (r.Stream != h.first.Stream || r.Sequence >= h.first.Sequence) && match(r)
	})
}

// Seals that do not lead from the last writer of the journal to the next one.
func TestReplicaRefusesABrokenChainOfSeals(t *testing.T) {
	v := successorWorld(t, 7688)
	next, third := reviewN2Launches(v)
	other := record.Launch{Node: next.Node, Incarnation: id(221)}
	for name, tc := range map[string]struct {
		build func(h *finishedSlot)
		want  error
		why   string
	}{
		"a link is missing": {func(h *finishedSlot) {
			h.reviewN2Links(h.old, next, 91)
			h.reviewN2Links(other, third, 92)
		}, fsapi.Invalid, "second lifetime seal"},
		"sealed again for another": {func(h *finishedSlot) {
			h.reviewN2Links(h.old, next, 91)
			h.reviewN2Links(h.old, third, 92)
		}, fsapi.Invalid, "second lifetime seal"},
		"the last link is missing":  {func(h *finishedSlot) { h.reviewN2Links(h.old, next, 91) }, fsapi.Invalid, "names other launches"},
		"the first link is missing": {func(h *finishedSlot) { h.reviewN2Links(next, third, 92) }, fsapi.Invalid, "names other launches"},
		"the first report is not here": {func(h *finishedSlot) {
			h.reviewN2Links(h.old, next, 91)
			delete(h.frames, h.last(h.c))
			h.reviewN2Links(next, third, 92)
		}, fsapi.Unavailable, "missing creator bytes"},
	} {
		h := publishedSlot(t, v, 1)
		tc.build(h)
		h.goesOn(third, h.c.Journal)
		h.refused(v, name, tc.want, tc.why)
	}
}

// Behind a cut the node may have lost A's frames before A's last one there. It then
// starts at that one. It must not call a history false for a seal that it cannot see.
func TestReplicaHandoverBehindATrimmedCut(t *testing.T) {
	v := successorWorld(t, 7689)
	next, third := reviewN2Launches(v)
	sealed := func(h *finishedSlot) { // for a launch that never came
		_, s := h.proves(next)
		h.seals(s)
	}
	more := func(h *finishedSlot) { h.accept(1, h.grant) } // a frame of A that hides what is before it
	for name, tc := range map[string]struct {
		before func(h *finishedSlot) // in A's part of the cut
		by     record.Launch
		links  func(h *finishedSlot) // behind it
		want   error
		why    string
	}{
		"nothing before":      {func(*finishedSlot) {}, third, func(h *finishedSlot) { h.reviewN2Links(h.old, third, 92) }, nil, ""},
		"other frames before": {func(h *finishedSlot) { more(h); more(h) }, third, func(h *finishedSlot) { h.reviewN2Links(h.old, third, 92) }, nil, ""},
		"a return before": {func(h *finishedSlot) { h.reviewN2Links(h.old, next, 91) }, third, func(h *finishedSlot) { h.reviewN2Links(h.old, third, 92) },
			fsapi.Invalid, "second lifetime seal"},
		"a return before, not seen": {func(h *finishedSlot) { h.reviewN2Links(h.old, next, 91); more(h) }, third, func(h *finishedSlot) { h.reviewN2Links(h.old, third, 92) },
			fsapi.Invalid, "ends in a frame of another launch"},
		"the only seal, not seen": {func(h *finishedSlot) { h.reviewN2Links(h.old, next, 91); more(h) }, next, func(*finishedSlot) {}, fsapi.Unavailable, "before the cut"},
		"the first of two, not seen": {func(h *finishedSlot) { h.reviewN2Links(h.old, next, 91); more(h) }, third, func(h *finishedSlot) { h.reviewN2Links(next, third, 92) },
			fsapi.Unavailable, "before the cut"},
		// The limit in the spec: a node with all frames refuses this one.
		"a seal for one that never came, not seen": {func(h *finishedSlot) { sealed(h); more(h) }, third, func(h *finishedSlot) { h.reviewN2Links(h.old, third, 92) }, nil, ""},
	} {
		h := publishedSlot(t, v, 1)
		slot, last := h.mapping(), h.last(h.c)
		tc.before(h)
		m := h.cuts(slot)
		m.Sources[1].Last, m.Sources[1].Through = &last, last.Sequence
		h.trimmed = trimmedHistory{h, h.last(h.a)}
		tc.links(h)
		h.goesOn(tc.by, h.c.Journal)
		if err := h.checksBehind(m, nil); !errors.Is(err, tc.want) || err != nil && !strings.Contains(err.Error(), tc.why) {
			t.Errorf("%s: %v; want %v (%s)", name, err, tc.want, tc.why)
		}
	}
}

// The reports are compared with C's journal as far as this node must have it: behind the
// cut. One that begins right there is whole, one that begins later is not.
func TestReplicaHandoverBehindATrimmedJournal(t *testing.T) {
	v := successorWorld(t, 7690)
	next, _ := reviewN2Launches(v)
	for name, lacks := range map[string]bool{"all behind the cut": false, "not the sync": true} {
		h := publishedSlot(t, v, 1)
		m := h.cuts(h.mapping())
		first := h.reviewN2bSync(h.old)
		h.reviewN2Links(h.old, next, 91)
		if lacks {
			first = h.last(h.c)
		}
		h.trimmed = trimmedHistory{h, first}
		h.goesOn(next, h.c.Journal)
		err := h.checksBehind(m, nil)
		if !lacks && err != nil || lacks && (!errors.Is(err, fsapi.Unavailable) || !strings.Contains(err.Error(), "missing frames of the journal")) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
