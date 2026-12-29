package powercut

import (
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/oldspace"
)

// The second look at the start cases (REVIEW-6m5-starts-2.md): what the cures of the first review
// leave open, and evidence that is good and must raise no alarm.

// removals calls do for at most n rounds whose removal was seen, without a quota.
func removals(es []RoundEvidence, n int, do func(e *RoundEvidence)) {
	for i := len(es) - 1; i >= 0 && n > 0; i-- {
		if es[i].Round.Jobs[0].Start.Quota == "" {
			do(&es[i])
			n--
		}
	}
}

var reviewAttacks2 = map[string]reviewAttack{
	// The removal begins only behind the sync of LAST. It was seen, and after the cut LAST names the
	// workspace of which it took a part.
	"S1 LAST was lost behind a removal": {startRemoval, func(t *testing.T, es []RoundEvidence) {
		removals(es, 2, func(e *RoundEvidence) {
			startOf(e).Cut.Last = "old"
			changeSpace(&startOf(e).Cut, "old", func(s *Space) { s.Marker = oldspace.Stopped })
		})
	}},
	"S1 LAST names a workspace that the cut took": {startRemoval, func(t *testing.T, es []RoundEvidence) {
		some(es, 12, "", func(e *RoundEvidence) {
			dropSpace(&startOf(e).Cut, "new")
			for i := range startOf(e).Steps {
				dropSpace(&startOf(e).Steps[i].After, "new")
			}
		})
	}},
	// One group of objects was gone, so the first step of the removal was synced. It is lost.
	"S1 the synced beginning of a removal was lost": {startRemoval, func(t *testing.T, es []RoundEvidence) {
		removals(es, 2, func(e *RoundEvidence) {
			changeSpace(&startOf(e).Cut, "old", func(s *Space) { s.Marker = oldspace.Stopped })
		})
	}},
	// The marker is synced before anything is in the workspace; objects were in it.
	"S2 the synced STARTING was lost": {startReplay, func(t *testing.T, es []RoundEvidence) {
		some(es, 4, "", func(e *RoundEvidence) { dropSpace(&startOf(e).Cut, "new") })
	}},
	// A daemon at its quota logs that commands get NO_SPACE. Then it panics for another reason.
	"S3 a panic behind the notice of little space": {startRemoval, func(t *testing.T, es []RoundEvidence) {
		some(es, 1, "", func(e *RoundEvidence) {
			dropSeen(e, seenHeld, seenRemoval)
			addSeen(e, seenRefused, "the daemon did not start: exit status 2: fsservice: the disk is short of space: until then such commands get NO_SPACE; panic: runtime error: index out of range")
			startOf(e).Cut.Last = "old"
			changeSpace(&startOf(e).Cut, "old", func(s *Space) { s.Marker, s.Progress = oldspace.Stopped, true })
		})
	}},
}

func TestReview2TheJudgeOfTheStarts(t *testing.T) {
	for name, x := range reviewAttacks2 {
		t.Run(strings.ReplaceAll(name, " ", "-"), func(t *testing.T) {
			es := madeUpStarts(t, x.c, 12)
			x.do(t, es)
			if v := JudgeStarts(es, nil)[0]; v.Verdict == Pass {
				t.Errorf("PASS:\n%s", startSaidOf(v))
			}
		})
	}
}

// TestReview2NoFalseAlarm: what a healthy daemon can leave is no FAIL.
func TestReview2NoFalseAlarm(t *testing.T) {
	good := map[string]reviewAttack{
		// ZFS keeps the order, not the last seconds: a removal of which some was seen is there with more.
		"the disk is behind what was seen of a removal": {startRemoval, func(t *testing.T, es []RoundEvidence) {
			removals(es, 2, func(e *RoundEvidence) {
				changeSpace(&startOf(e).Cut, "old", func(s *Space) { s.Files, s.Bytes = 8, 800 })
			})
		}},
		"the removal had only its marker left": {startRemoval, func(t *testing.T, es []RoundEvidence) {
			removals(es, 2, func(e *RoundEvidence) {
				changeSpace(&startOf(e).Cut, "old", func(s *Space) { s.Files, s.Bytes, s.Progress = 0, 0, false })
			})
		}},
		"the old workspace went while the round wrote": {startAfterLast, func(t *testing.T, es []RoundEvidence) {
			some(es, 12, pointServed, func(e *RoundEvidence) {
				dropSpace(&startOf(e).Cut, "old")
				for i := range startOf(e).Steps {
					dropSpace(&startOf(e).Steps[i].After, "old")
				}
			})
		}},
		"LAST of the first round was not synced yet": {startAfterLast, func(t *testing.T, es []RoundEvidence) {
			some(es, 1, pointLast, func(e *RoundEvidence) {
				startOf(e).Cut.Last = "old"
				changeSpace(&startOf(e).Cut, "new", func(s *Space) { s.Marker = oldspace.Starting })
				startOf(e).Steps[0].Said, startOf(e).Steps[1].Said = nil, nil
			})
		}},
		"STOPPED was not synced yet": {startStop, func(t *testing.T, es []RoundEvidence) {
			es[1].Acks.Seen[len(es[1].Acks.Seen)-1].AtMS = es[1].Cut.GoneMS - 600
			changeSpace(&startOf(&es[1]).Cut, "new", func(s *Space) { s.Marker = oldspace.Marker })
		}},
		"REUSE of a start that was held was not synced yet": {startTrim, func(t *testing.T, es []RoundEvidence) {
			dropSeen(&es[0], seenServes)
			startOf(&es[0]).Cut.Reuse = ""
		}},
	}
	for name, x := range good {
		t.Run(strings.ReplaceAll(name, " ", "-"), func(t *testing.T) {
			es := madeUpStarts(t, x.c, 12)
			x.do(t, es)
			for _, w := range JudgeStarts(es, nil) {
				if w.Verdict != Pass {
					t.Error(startSaidOf(w))
				}
			}
		})
	}
}
