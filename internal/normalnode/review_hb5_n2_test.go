package normalnode

// Attacks of the independent review of hb5 note N2 (a slot that a successor
// finished, in the replay of a replica). A red test here shows a fault.

import (
	"context"
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/verify"
	"git.buetow.org/homelabfs/internal/storage"
)

// reviewN2Links writes next's report of h's journal and A's seal old -> next,
// as they must be for the frames that are there now.
func (h *finishedSlot) reviewN2Links(old, next record.Launch, attempt byte, unresolved ...record.NormalRef) {
	h.t.Helper()
	last := h.last(h.c)
	r := record.LifetimeReport{Authority: h.hash, Old: old, Successor: next, Attempt: id(attempt), VerifiedThrough: last.Sequence, Last: &last, Exclusion: record.Hash{attempt}}
	for _, ref := range h.streams[h.c] {
		if ref.Creator != old {
			continue
		}
		switch ref.Kind {
		case record.NormalFragmentKind:
			r.Fragments = append(r.Fragments, ref)
		case record.NormalChoiceKind:
			r.Choices = append(r.Choices, ref)
		case record.NormalResultKind:
			r.Results = append(r.Results, ref)
		}
	}
	s := record.LifetimeSeal{Authority: h.hash, Old: old, Successor: next, Attempt: r.Attempt, State: 1, IssuedThrough: h.g.Slot.Serial, Unresolved: unresolved, Exclusion: r.Exclusion}
	for _, ref := range h.streams[h.a] {
		if g, ok := reviewBootstrapRecord(h.t, h.frames, ref).Payload.(record.NormalGrant); ok && g.OriginLaunch == old {
			s.Grants, s.State = append(s.Grants, ref), 2
		}
	}
	s.Reports = []record.NormalRef{h.appends(h.c, next, r.Attempt, r)}
	h.seals(s)
}

// reviewN2Grants is A's next grant, to by in h's journal. Nothing of it reaches by's disk.
func (h *finishedSlot) reviewN2Grants(by record.Launch) {
	h.t.Helper()
	cut := h.cut
	g, ok := h.later[cut.Slot.Serial+1]
	if !ok {
		h.t.Fatal("no later write")
	}
	journal := h.c.Journal
	g.Predecessor, g.OriginLaunch, g.Origin.Journal = &cut, by, journal
	g.Cuts = slices.Clone(g.Cuts)
	for i := range g.Cuts {
		g.Cuts[i].Selected = cut
	}
	h.g, h.c = g, g.Origin
	h.grant = h.appends(h.a, h.authority.Sequencer, g.Operation, g)
}

func reviewN2Launches(v *viewWorld) (next, third record.Launch) {
	node := v.nodes[roleC].launch.Node
	return record.Launch{Node: node, Incarnation: id(201)}, record.Launch{Node: node, Incarnation: id(211)}
}

// The spec: "If Old left none open, the first slot of S here needs seal and
// report too". Here the first slot that A grants to the second launch in the
// first one's journal has no seal and no report between those two. Only its end,
// by a third launch, has one. The same slot is refused if the second launch
// wrote its fragment itself.
func TestReviewHb5N2UnprovenOwnerOfAFinishedSlot(t *testing.T) {
	v := successorWorld(t, 7701)
	next, third := reviewN2Launches(v)
	for name, tc := range map[string]struct{ linked, saved, want bool }{
		"linked, saved":       {true, true, true},
		"linked, unsaved":     {true, false, true},
		"not linked, saved":   {false, true, false},
		"not linked, unsaved": {false, false, false},
	} {
		h := publishedSlot(t, v, 1)
		if tc.linked {
			h.reviewN2Links(h.old, next, 91)
		}
		h.reviewN2Grants(next)
		if tc.saved {
			h.stages(next)
		}
		h.reviewN2Links(next, third, 92, h.grant)
		if !tc.saved {
			h.stages(third)
		}
		h.chooses(third, 2)
		h.selects()
		h.results(third)
		s, err := h.replays(v)
		if (err == nil) != tc.want {
			t.Errorf("%s: %v, want accepted %v", name, err, tc.want)
		}
		if s != nil {
			closeReplicaView(t, s)
		}
	}
}

// Two returns of C without a write in between, then its third launch goes on in
// the same journal. Each change has its seal and its report. With a checkpoint
// between the two seals the same frames are accepted.
func TestReviewHb5N2TwoReturnsBeforeTheNextWrite(t *testing.T) {
	v := successorWorld(t, 7702)
	next, third := reviewN2Launches(v)
	for name, build := range map[string]func() *finishedSlot{
		"nothing open": func() *finishedSlot {
			h := publishedSlot(t, v, 1)
			h.reviewN2Links(h.old, next, 91)
			return h
		},
		"the second finished a slot": func() *finishedSlot {
			h := openWrite(t, v, 1, true)
			h.succeeds(next)
			h.selects()
			h.results(next)
			return h
		},
	} {
		h := build()
		h.reviewN2Links(next, third, 92)
		h.goesOn(third, h.c.Journal)
		s, err := h.replays(v)
		if err != nil {
			t.Errorf("%s: a proven history is refused: %v", name, err)
		}
		if s != nil {
			closeReplicaView(t, s)
		}
	}
}

// A seals first and C saves its report after that. A checkpoint of A in between
// has the seal in its cut of A's journal, and not the report in that of C's.
func TestReviewHb5N2CutBetweenSealAndReport(t *testing.T) {
	v := successorWorld(t, 7703)
	next, _ := reviewN2Launches(v)
	h := publishedSlot(t, v, 1)
	slot := h.mapping()
	r, s := h.proves(next)
	h.seals(s)
	m := h.cuts(slot)
	h.hold(r.Raw)
	h.goesOn(next, h.c.Journal)
	if err := h.checksBehind(m, h.granted(h.old)); err != nil {
		t.Errorf("a proven history is refused behind this checkpoint: %v", err)
	}
}

// The report says that the old launch chose nothing, but this node holds that
// launch's COMMIT in the prefix which the report claims to have verified.
func TestReviewHb5N2ReportHidesAHeldCommit(t *testing.T) {
	v := successorWorld(t, 7704)
	next, _ := reviewN2Launches(v)
	for _, slot := range []uint64{1, 2} {
		h := openWrite(t, v, slot, true)
		h.forges(next, func(r *record.LifetimeReport, s *record.LifetimeSeal) {
			r.Choices = slices.DeleteFunc(slices.Clone(r.Choices), func(ref record.NormalRef) bool { return ref == h.choice })
			s.Unresolved = []record.NormalRef{h.grant}
		})
		h.chooses(next, 2)
		h.selects()
		h.results(next)
		s, err := h.replays(v)
		if s != nil {
			closeReplicaView(t, s)
			t.Errorf("slot %d: accepted, against a COMMIT that this node holds", slot)
		} else {
			t.Logf("slot %d: %v", slot, err)
		}
	}
}

// Gaps and a swapped order in A's stream between grant and receipt.
func TestReviewHb5N2HolesInAsStream(t *testing.T) {
	v := successorWorld(t, 7705)
	next, _ := reviewN2Launches(v)
	build := func() *finishedSlot {
		h := openWrite(t, v, 2, false)
		h.succeeds(next)
		h.chooses(next, 2)
		h.selects()
		h.results(next)
		return h
	}
	n := len(build().streams[build().a])
	refused := 0
	for i := range n { // each single frame of A missing
		h := build()
		ref := h.streams[h.a][i]
		delete(h.frames, ref)
		s, err := h.replays(v)
		if s != nil {
			t.Errorf("accepted without A's frame %d (kind %d)", ref.Sequence, ref.Kind)
			closeReplicaView(t, s)
		} else if errors.Is(err, fsapi.Unavailable) {
			refused++
		} else {
			t.Errorf("frame %d (kind %d) is not here, and that is %v", ref.Sequence, ref.Kind, err)
		}
	}
	t.Logf("%d of %d UNAVAILABLE", refused, n)
	h := build() // two frames of A in the wrong order
	at := slices.IndexFunc(h.streams[h.a], func(r record.NormalRef) bool { return r.Kind == record.NormalLifetimeSealKind })
	refs := h.streams[h.a]
	refs[at], refs[at+1] = refs[at+1], refs[at]
	if s, err := h.replays(v); s != nil || err == nil {
		t.Error("accepted with a source that swaps A's frames")
	}
}

// The live path. A's verifier has no Journals, and its view now lets any launch
// of the origin's node hold the stream. So with that verifier every form must
// still be refused before the view shows it: with frames of the successor, and
// with the old launch's own frames under another holder's name.
func TestReviewHb5N2LiveVerifierStillRefuses(t *testing.T) {
	v := successorWorld(t, 7706)
	next, third := reviewN2Launches(v)
	forms := map[string]func(slot uint64) (*finishedSlot, func(*logicalview.Evidence)){
		"declined": func(slot uint64) (*finishedSlot, func(*logicalview.Evidence)) {
			h := openWrite(t, v, slot, false)
			h.succeeds(next)
			h.chooses(next, 2)
			h.selects()
			h.results(next)
			return h, nil
		},
		"result": func(slot uint64) (*finishedSlot, func(*logicalview.Evidence)) {
			h := openWrite(t, v, slot, true)
			h.succeeds(next)
			h.selects()
			h.results(next)
			return h, nil
		},
		"another holder of an ordinary slot": func(slot uint64) (*finishedSlot, func(*logicalview.Evidence)) {
			return publishedSlot(t, v, slot), func(e *logicalview.Evidence) { e.Sources[0].Holder = third }
		},
		"two holders, none the origin's launch": func(slot uint64) (*finishedSlot, func(*logicalview.Evidence)) {
			return publishedSlot(t, v, slot), func(e *logicalview.Evidence) {
				two := e.Sources[0]
				e.Sources[0].Holder, two.Holder = third, next
				e.Sources = append(e.Sources, two)
			}
		},
		"ordinary": func(slot uint64) (*finishedSlot, func(*logicalview.Evidence)) { return publishedSlot(t, v, slot), nil },
	}
	for name, form := range forms {
		for _, slot := range []uint64{1, 2} {
			for _, journals := range []bool{false, true} {
				h, change := form(slot)
				err := h.reviewN2Shows(v, slot, journals, change)
				want := name == "ordinary" || journals && change == nil
				if (err == nil) != want {
					t.Errorf("%s, slot %d, journals %v: %v; want shown %v", name, slot, journals, err, want)
				}
			}
		}
	}
}

// reviewN2Shows replays h with nothing but the view's own verifier.
func (h *finishedSlot) reviewN2Shows(v *viewWorld, slot uint64, journals bool, change func(*logicalview.Evidence)) error {
	t := h.t
	t.Helper()
	snapshot, _, err := EmptyBaseline{Limits: storeLimits, MaxBytes: 1 << 20, Shared: true}.BaselineFor(t.Context(), h.authority)
	if err != nil {
		t.Fatal(err)
	}
	c := verify.Config{Authority: h.authority, Frames: h, Delegate: viewTrust{}}
	if journals {
		c.Journals = h
	}
	verifier, err := verify.New(c)
	if err != nil {
		t.Fatal(err)
	}
	suffix, err := fsservice.GenesisSuffix(h.first().Baseline, h.cut, 8, h)
	if err != nil {
		t.Fatal(err)
	}
	inner := suffix.Next
	suffix.Next = func(ctx context.Context, i int, before storage.Image) (logicalview.Claim, error) {
		c, err := inner(ctx, i, before)
		if err == nil && change != nil && c.Stage.Slot.Serial == slot {
			change(c.Evidence)
		}
		return c, err
	}
	limits := v.nodes[roleB].r.roles.cfg.Limits.WithDefaults()
	budget, err := viewBudgetFor(limits)
	if err != nil {
		t.Fatal(err)
	}
	s, err := logicalview.ReplayGenesis(t.Context(), logicalview.Config{Authority: h.authority, Generation: id(150), Baseline: []storage.Snapshot{snapshot}, Budget: budget, Verifier: verifier, Limits: limits},
		logicalview.GenesisReplay{Suffix: suffix, Check: func(context.Context, storage.Image, logicalview.Claim) error { return nil }, Confirm: func(context.Context) error { return nil }})
	if s != nil {
		closeReplicaView(t, s)
	}
	return err
}
