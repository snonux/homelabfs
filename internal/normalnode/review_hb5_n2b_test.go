package normalnode

// Second look at hb5 note N2: the chain of seals, where the search for it
// starts, and what a report can hide. A red test here shows a fault.

import (
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// reviewN2bLink is reviewN2Links with a change of the report and the seal.
// change gets the seal before it names the report.
func (h *finishedSlot) reviewN2bLink(old, next record.Launch, attempt byte, change func(*record.LifetimeReport, *record.LifetimeSeal)) {
	h.t.Helper()
	last := h.last(h.c)
	r := record.LifetimeReport{Authority: h.hash, Old: old, Successor: next, Attempt: id(attempt), VerifiedThrough: last.Sequence, Last: &last, Exclusion: record.Hash{attempt}}
	for _, ref := range h.streams[h.c] {
		if ref.Creator == old {
			switch ref.Kind {
			case record.NormalFragmentKind:
				r.Fragments = append(r.Fragments, ref)
			case record.NormalChoiceKind:
				r.Choices = append(r.Choices, ref)
			case record.NormalResultKind:
				r.Results = append(r.Results, ref)
			}
		}
	}
	s := record.LifetimeSeal{Authority: h.hash, Old: old, Successor: next, Attempt: r.Attempt, State: 1, IssuedThrough: h.g.Slot.Serial, Exclusion: r.Exclusion}
	for _, ref := range h.streams[h.a] {
		if g, ok := reviewBootstrapRecord(h.t, h.frames, ref).Payload.(record.NormalGrant); ok && g.OriginLaunch == old {
			s.Grants, s.State = append(s.Grants, ref), 2
		}
	}
	if change != nil {
		change(&r, &s)
	}
	s.Reports = []record.NormalRef{h.appends(h.c, next, r.Attempt, r)}
	h.seals(s)
}

func (h *finishedSlot) reviewN2bStray(by record.Launch) record.NormalRef {
	return h.appends(h.c, by, h.g.Operation, record.OriginFragment{GrantBytes: h.frames[h.grant]})
}

// reviewN2bSync is a sync of by, behind the last published slot.
func (h *finishedSlot) reviewN2bSync(by record.Launch) record.NormalRef {
	cut := h.cut
	if cut.Certificate == (record.NormalRef{}) {
		cut = *h.g.Predecessor
	}
	cuts, last := []record.NormalCut{{Volume: h.c.Volume, Selected: cut}}, h.last(h.a)
	return h.appends(h.c, by, id(78), record.NormalBarrier{Authority: h.authority, Origin: h.c, Recipient: h.authority.Sequencer, Cuts: cuts,
		Sources: []record.SourceCoverage{{Stream: h.a, Holder: h.authority.Sequencer, Through: last.Sequence, Last: last}}})
}

// Chains that are wrong in one link, at the slot of the last launch and at one
// that the last launch only got and a fourth ends.
func TestReviewHb5N2bWrongLinks(t *testing.T) {
	v := successorWorld(t, 7711)
	next, third := reviewN2Launches(v)
	fourth := record.Launch{Node: next.Node, Incarnation: id(221)}
	for name, tc := range map[string]struct {
		build func(h *finishedSlot)
		takes bool
	}{
		"whole": {func(h *finishedSlot) {
			h.reviewN2bLink(h.old, next, 91, nil)
			h.reviewN2bLink(next, third, 92, nil)
		}, true},
		"first of another authority": {func(h *finishedSlot) {
			h.reviewN2bLink(h.old, next, 91, func(r *record.LifetimeReport, s *record.LifetimeSeal) { r.Authority[0] ^= 1; s.Authority[0] ^= 1 })
			h.reviewN2bLink(next, third, 92, nil)
		}, false},
		"first leaves a slot open": {func(h *finishedSlot) {
			h.reviewN2bLink(h.old, next, 91, func(_ *record.LifetimeReport, s *record.LifetimeSeal) { s.Unresolved = []record.NormalRef{h.grant} })
			h.reviewN2bLink(next, third, 92, nil)
		}, false},
		"first is past the slot": {func(h *finishedSlot) {
			h.reviewN2bLink(h.old, next, 91, func(_ *record.LifetimeReport, s *record.LifetimeSeal) { s.IssuedThrough++ })
			h.reviewN2bLink(next, third, 92, nil)
		}, false},
		"first report hides the result it ends in": {func(h *finishedSlot) {
			h.reviewN2bLink(h.old, next, 91, func(r *record.LifetimeReport, _ *record.LifetimeSeal) { r.Results = nil })
			h.reviewN2bLink(next, third, 92, nil)
		}, false},
		"seals in the wrong order": {func(h *finishedSlot) {
			h.reviewN2bLink(h.old, next, 91, nil)
			h.reviewN2bLink(next, third, 92, nil)
			refs := h.streams[h.a]
			n := len(refs)
			first, second := reviewBootstrapRecord(t, h.frames, refs[n-2]).Payload.(record.LifetimeSeal), reviewBootstrapRecord(t, h.frames, refs[n-1]).Payload.(record.LifetimeSeal)
			delete(h.frames, refs[n-2])
			delete(h.frames, refs[n-1])
			h.streams[h.a] = refs[:n-2]
			h.seals(second)
			h.seals(first)
		}, false},
		"on past the launch of the slot": {func(h *finishedSlot) {
			h.reviewN2bLink(h.old, next, 91, nil)
			h.reviewN2bLink(next, third, 92, nil)
			h.reviewN2bLink(third, fourth, 93, nil)
		}, false},
		"a launch that ended writes between the reports": {func(h *finishedSlot) {
			h.reviewN2bLink(h.old, next, 91, nil)
			h.reviewN2bStray(h.old)
			h.reviewN2bLink(next, third, 92, nil)
		}, false},
		"the second had an unpublished write": {func(h *finishedSlot) {
			h.reviewN2bLink(h.old, next, 91, nil)
			h.reviewN2bStray(next)
			h.reviewN2bLink(next, third, 92, nil)
		}, false},
	} {
		for _, unsaved := range []bool{false, true} {
			h := publishedSlot(t, v, 1)
			tc.build(h)
			if unsaved {
				h.reviewN2Grants(third)
				h.reviewN2Links(third, fourth, 94, h.grant)
				h.stages(fourth)
				h.chooses(fourth, 2)
				h.selects()
				h.results(fourth)
			} else {
				h.goesOn(third, h.c.Journal)
			}
			s, err := h.replays(v)
			if (err == nil) != tc.takes {
				t.Errorf("%s, unsaved %v: %v, want accepted %v", name, unsaved, err, tc.takes)
			}
			if s != nil {
				closeReplicaView(t, s)
			}
		}
	}
}

// What stands behind the last published slot and a sync that ends the journal is
// not listed. The report is false, and this node holds the frames that say so.
func TestReviewHb5N2bWriteHiddenBehindASync(t *testing.T) {
	v := successorWorld(t, 7712)
	next, _ := reviewN2Launches(v)
	hide := func(r *record.LifetimeReport, stray record.NormalRef) {
		r.Fragments = slices.DeleteFunc(slices.Clone(r.Fragments), func(ref record.NormalRef) bool { return ref == stray })
	}
	h := publishedSlot(t, v, 1)
	stray := h.reviewN2bStray(h.old)
	h.reviewN2bSync(h.old)
	h.reviewN2bLink(h.old, next, 91, func(r *record.LifetimeReport, _ *record.LifetimeSeal) { hide(r, stray) })
	h.goesOn(next, h.c.Journal)
	if s, err := h.replays(v); err == nil {
		closeReplicaView(t, s)
		t.Error("handover: accepted")
	}
	h = openWrite(t, v, 2, true) // the old COMMIT, a sync, and a DECLINE of the next
	h.reviewN2bSync(h.old)
	h.reviewN2bLink(h.old, next, 92, func(r *record.LifetimeReport, s *record.LifetimeSeal) {
		r.Choices = slices.DeleteFunc(slices.Clone(r.Choices), func(ref record.NormalRef) bool { return ref == h.choice })
		s.Unresolved = []record.NormalRef{h.grant}
	})
	h.chooses(next, 2)
	h.selects()
	h.results(next)
	if s, err := h.replays(v); err == nil {
		closeReplicaView(t, s)
		t.Error("DECLINE against a held COMMIT: accepted")
	}
}

// A true history: A seals, a checkpoint of A has the seal, and C saves its report
// after it. A node that no longer has A's frames before the cut cannot know that
// the seal is there. That is a frame that is not here, and no contradiction.
func TestReviewHb5N2bTrimmedBehindTheSeal(t *testing.T) {
	v := successorWorld(t, 7713)
	next, _ := reviewN2Launches(v)
	for _, trimmed := range []bool{false, true} {
		h := publishedSlot(t, v, 1)
		slot := h.mapping()
		r, s := h.proves(next)
		h.seals(s)
		m := h.cuts(slot)
		if trimmed {
			h.trimmed = trimmedHistory{h, h.last(h.a)}
		}
		h.hold(r.Raw)
		h.goesOn(next, h.c.Journal)
		err := h.checksBehind(m, h.granted(h.old))
		if !trimmed && err != nil || trimmed && err != nil && !errors.Is(err, fsapi.Unavailable) {
			t.Errorf("trimmed %v: %v", trimmed, err)
		}
	}
}

// A seal before the cut's end for a launch that never came. Whether this node has
// A's frames before the cut must not decide between accepted and refused.
func TestReviewHb5N2bHiddenSealWithoutReport(t *testing.T) {
	v := successorWorld(t, 7714)
	next, third := reviewN2Launches(v)
	got := map[bool]bool{}
	for _, trimmed := range []bool{false, true} {
		h := publishedSlot(t, v, 1)
		slot := h.mapping()
		_, s := h.proves(next)
		h.seals(s)
		m := h.cuts(slot)
		if trimmed {
			h.trimmed = trimmedHistory{h, h.last(h.a)}
		}
		h.reviewN2Links(h.old, third, 92)
		h.goesOn(third, h.c.Journal)
		err := h.checksBehind(m, h.granted(h.old))
		got[trimmed] = err == nil
		t.Logf("trimmed %v: %v", trimmed, err)
	}
	if got[false] != got[true] {
		t.Error("accepted by the node that has lost the frames, refused by the one that has them")
	}
}
