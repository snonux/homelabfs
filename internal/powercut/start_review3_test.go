package powercut

import (
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/oldspace"
)

// The third look at the start cases (REVIEW-6m5-starts-3.md).

// refusedAtQuota makes the last round with the replay at the quota one whose start was refused.
func refusedAtQuota(es []RoundEvidence, why string) {
	for i := len(es) - 1; i >= 0; i-- {
		if es[i].Round.Jobs[0].Start.Quota == quotaReplay {
			dropSeen(&es[i], seenHeld, seenRemoval)
			addSeen(&es[i], seenRefused, "the daemon did not start: exit status 1: "+why)
			startOf(&es[i]).Cut.Last = "old"
			changeSpace(&startOf(&es[i]).Cut, "old", func(s *Space) { s.Marker, s.Progress = oldspace.Stopped, true })
			return
		}
	}
}

const full = "IO: index commit 2: write /v/index.db: disc quota exceeded"

var reviewAttacks3 = map[string]reviewAttack{
	// A daemon that is refused closes its store, and at the quota that fails too. Run r5, round 2, has
	// both errors in one text. So any reason at all is followed by one that speaks of space.
	"T1 another reason, and then the full disk at the close": {startRemoval, func(t *testing.T, es []RoundEvidence) {
		refusedAtQuota(es, "homelabfs: recover genesis: the journal is damaged: bad checksum; "+full)
	}},
	// LAST is replaced by a rename, so there is always one. After the cut there is none.
	"T2 LAST is gone": {startReplay, func(t *testing.T, es []RoundEvidence) {
		some(es, 12, "", func(e *RoundEvidence) { startOf(e).Cut.Last = "" })
	}},
	"T2 LAST is gone behind a refused start": {startRemoval, func(t *testing.T, es []RoundEvidence) {
		refusedAtQuota(es, "homelabfs: recover genesis: "+full)
		for i := range es {
			if _, refused := es[i].seen(seenRefused); refused {
				startOf(&es[i]).Cut.Last = ""
			}
		}
	}},
}

func TestReview3TheJudgeOfTheStarts(t *testing.T) {
	for name, x := range reviewAttacks3 {
		t.Run(strings.ReplaceAll(name, " ", "-"), func(t *testing.T) {
			es := madeUpStarts(t, x.c, 12)
			x.do(t, es)
			if v := JudgeStarts(es, nil)[0]; v.Verdict == Pass {
				t.Errorf("PASS:\n%s", startSaidOf(v))
			}
		})
	}
}

// TestReview3RefusedForSpace: the two refusals that the runs had are for want of space, and no FAIL.
func TestReview3RefusedForSpace(t *testing.T) {
	for _, why := range []string{
		"homelabfs: recover genesis into retained workspace /v/w: IO: index commit 1: write /v/w/data/index.db: disc quota exceeded",
		"fsservice: the store stopped serving: " + full + "; homelabfs: listen unix /v/admin.sock: bind: disc quota exceeded; " + full,
	} {
		es := madeUpStarts(t, startRemoval, 12)
		refusedAtQuota(es, why)
		if v := JudgeStarts(es, nil)[0]; v.Verdict != Pass {
			t.Error(startSaidOf(v))
		}
	}
}

// TestReview3CasesOneAndFourStillAsk: the cures of S1 and S2 at their edges.
func TestReview3CasesOneAndFourStillAsk(t *testing.T) {
	held := func(e *RoundEvidence, of string) {
		for i := range e.Acks.Seen {
			if e.Acks.Seen[i].What == seenHeld {
				e.Acks.Seen[i].Of = of
			}
		}
	}
	for name, x := range map[string]struct {
		c    int
		do   func(e *RoundEvidence)
		fail bool
	}{
		"ten groups are more than none": {startRemoval, func(e *RoundEvidence) {
			held(e, "10 of 171 groups of objects are gone")
			changeSpace(&startOf(e).Cut, "old", func(s *Space) { s.Marker = oldspace.Stopped })
		}, true},
		"no group was gone": {startRemoval, func(e *RoundEvidence) {
			held(e, "0 of 171 groups of objects are gone")
			changeSpace(&startOf(e).Cut, "old", func(s *Space) { s.Marker = oldspace.Stopped })
		}, false},
		"the new marker": {startRemoval, func(e *RoundEvidence) {
			changeSpace(&startOf(e).Cut, "new", func(s *Space) { s.Marker = oldspace.Starting })
		}, true},
		"no object was made": {startReplay, func(e *RoundEvidence) {
			held(e, "0 of 300 objects")
			dropSpace(&startOf(e).Cut, "new")
		}, false},
		"the marker of the replay": {startReplay, func(e *RoundEvidence) {
			changeSpace(&startOf(e).Cut, "new", func(s *Space) { s.Marker = "" })
		}, true},
	} {
		es := madeUpStarts(t, x.c, 12)
		x.do(&es[slices.IndexFunc(es, func(e RoundEvidence) bool { return e.Round.Jobs[0].Start.Quota == "" })])
		if v := JudgeStarts(es, nil)[0]; (v.Verdict == Fail) != x.fail {
			t.Errorf("%s: %s", name, startSaidOf(v))
		}
	}
}
