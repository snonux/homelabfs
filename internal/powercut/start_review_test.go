package powercut

import (
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/oldspace"
)

// The independent review of the start cases (REVIEW-6m5-starts.md). Each test changes good
// evidence into evidence of a fault, and wants anything but a PASS. Each of them got a PASS before
// the cures.

// reviewAttack changes the rounds of one case.
type reviewAttack struct {
	c  int
	do func(t *testing.T, es []RoundEvidence)
}

// some calls do for at most n rounds with that point, the last ones first, so that eight stay good.
func some(es []RoundEvidence, n int, point string, do func(e *RoundEvidence)) (done int) {
	for i := len(es) - 1; i >= 0 && done < n; i-- {
		if j := es[i].Round.Jobs[0]; point == "" || j.Point == point {
			do(&es[i])
			done++
		}
	}
	return done
}

// itServed: the daemon of the round said that it is ready.
func itServed(e *RoundEvidence) { addSeen(e, seenServes, "new") }

func dropSpace(l *Look, id string) {
	l.Spaces = slices.DeleteFunc(slices.Clone(l.Spaces), func(s Space) bool { return s.ID == id })
}

func changeSpace(l *Look, id string, do func(s *Space)) {
	l.Spaces = slices.Clone(l.Spaces)
	for i := range l.Spaces {
		if l.Spaces[i].ID == id {
			do(&l.Spaces[i])
		}
	}
}

func dropSeen(e *RoundEvidence, what ...string) {
	e.Acks.Seen = slices.DeleteFunc(slices.Clone(e.Acks.Seen), func(s Seen) bool { return slices.Contains(what, s.What) })
}

// addSeen puts an event of the round behind the others.
func addSeen(e *RoundEvidence, what, of string) {
	e.Acks.Seen = append(slices.Clone(e.Acks.Seen), Seen{49_900, what, of})
}

var reviewAttacks = map[string]reviewAttack{
	// A daemon serves only after it synced LAST. In four rounds it served and acknowledged ten
	// commands, and after the cut LAST names the workspace before: a synced name is lost.
	"R1 a synced LAST was lost": {startAfterLast, func(t *testing.T, es []RoundEvidence) {
		some(es, 4, pointServed, func(e *RoundEvidence) { itServed(e); startOf(e).Cut.Last = "old" })
	}},
	// LAST names a workspace whose directory is not there: the very evidence of case 2.
	"R1 the workspace that LAST names is not there after the cut": {startAfterLast, func(t *testing.T, es []RoundEvidence) {
		some(es, 4, pointServed, func(e *RoundEvidence) {
			itServed(e)
			dropSpace(&startOf(e).Cut, "new")
			for i := range startOf(e).Steps {
				dropSpace(&startOf(e).Steps[i].After, "new")
				startOf(e).Steps[i].Said = nil
			}
		})
	}},
	// The list wants "the workspace of the cut must stay, with the error". Here it stayed twice
	// without a word, or the index did not read.
	"R1 the error of the lost end never came": {startAfterLast, func(t *testing.T, es []RoundEvidence) {
		some(es, 4, pointServed, func(e *RoundEvidence) {
			itServed(e)
			for i := range startOf(e).Steps {
				startOf(e).Steps[i].Said = []string{"ERROR a workspace of an earlier start stays: it cannot be compared with the journal workspace=new error=\"its index: bad page\""}
			}
		})
	}},
	// STOPPED is synced before the daemon ends. Six seconds later it is gone.
	"R1 a synced STOPPED was lost": {startStop, func(t *testing.T, es []RoundEvidence) {
		some(es, 3, pointStopped, func(e *RoundEvidence) {
			changeSpace(&startOf(e).Cut, "new", func(s *Space) { s.Marker = oldspace.Marker })
		})
	}},
	// The journal of the cut itself lacks what a workspace knows, in every round.
	"R2 the journal of the cut has lost its end, says the log": {startReplay, func(t *testing.T, es []RoundEvidence) {
		some(es, 12, "", func(e *RoundEvidence) {
			s := &startOf(e).Steps[0]
			s.Said = []string{"ERROR " + saidAhead + " workspace=old error=\"the journal does not have all " + saidOperation + "9\""}
			s.After.Spaces = append(slices.Clone(s.After.Spaces), madeUpSpace("old", oldspace.Stopped, 2))
		})
	}},
	// The index that a start at the quota synced does not read: the list wants that it is durable.
	"R2 the index of a start at the quota does not read": {startRemoval, func(t *testing.T, es []RoundEvidence) {
		some(es, 12, "", func(e *RoundEvidence) {
			startOf(e).Steps[0].Said = []string{"ERROR a workspace of an earlier start stays: it cannot be compared with the journal workspace=new error=\"its index: bad page\""}
		})
	}},
	// REUSE was synced before the daemon served, and is gone after the cut, in every round.
	"R3 a synced REUSE was lost": {startTrim, func(t *testing.T, es []RoundEvidence) {
		some(es, 12, "", func(e *RoundEvidence) {
			itServed(e)
			startOf(e).Cut.Reuse = ""
			startOf(e).Steps[0].Taken = "built anew: " + notReused
		})
	}},
	// The start at the quota was refused, and not for want of space.
	"R4 a refusal for another reason is a sample": {startRemoval, func(t *testing.T, es []RoundEvidence) {
		some(es, 12, "", func(e *RoundEvidence) {
			if e.Round.Jobs[0].Start.Quota != quotaReplay {
				return
			}
			dropSeen(e, seenHeld, seenRemoval)
			addSeen(e, seenRefused, "the daemon did not start: exit status 2: panic: runtime error: index out of range")
			startOf(e).Cut.Last = "old"
		})
	}},
	"R4 a refusal before the quota fell": {startRemoval, func(t *testing.T, es []RoundEvidence) {
		some(es, 1, pointRemoval, func(e *RoundEvidence) {
			dropSeen(e, seenHeld, seenRemoval, seenQuota)
			addSeen(e, seenRefused, "the daemon did not start: exit status 1: the journal is damaged")
			startOf(e).Cut.Last = "old"
		})
	}},
	// The start of the round took half of the workspace without a marker, before the first look
	// after the cut. The look at the end of the round before had it whole.
	"R5 evidence went in the round itself": {startRemoval, func(t *testing.T, es []RoundEvidence) {
		some(es, 1, "", func(e *RoundEvidence) {
			lose := func(s *Space) { s.Files, s.Bytes, s.Progress = 1, 1, false }
			changeSpace(&startOf(e).Cut, "bare", lose)
			for i := range startOf(e).Steps {
				changeSpace(&startOf(e).Steps[i].After, "bare", lose)
			}
		})
	}},
	// Objects are gone, and the disk does not say that a removal began: a half workspace that
	// looks whole. That is what the durable first step of a removal has to prevent.
	"R6 a half removed workspace looks whole": {startRemoval, func(t *testing.T, es []RoundEvidence) {
		some(es, 1, "", func(e *RoundEvidence) {
			changeSpace(&startOf(e).Cut, "old", func(s *Space) { s.Marker, s.Files, s.Bytes = oldspace.Stopped, 2, 20 })
		})
	}},
	// The plan said an early part; the daemon was held when all was made.
	"R7 each replay was held at its very end": {startReplay, func(t *testing.T, es []RoundEvidence) {
		some(es, 12, "", func(e *RoundEvidence) {
			dropSeen(e, seenHeld)
			addSeen(e, seenHeld, "3500 of 3500 objects")
		})
	}},
	// The rename to REMOVING went through each time: the quota refused nothing.
	"R8 no removal met the quota": {startRemoval, func(t *testing.T, es []RoundEvidence) {
		some(es, 12, "", func(e *RoundEvidence) {
			changeSpace(&startOf(e).Cut, "old", func(s *Space) { s.Marker, s.Progress = oldspace.Removing, true })
		})
	}},
	// Each round of the replay at the quota was refused: neither the index nor LAST was seen there.
	"R8 every start at the quota was refused": {startRemoval, func(t *testing.T, es []RoundEvidence) {
		some(es, 12, "", func(e *RoundEvidence) {
			if e.Round.Jobs[0].Start.Quota != quotaReplay {
				return
			}
			dropSeen(e, seenHeld, seenRemoval)
			addSeen(e, seenRefused, "the daemon did not start: exit status 1: no space")
			startOf(e).Cut.Last = "old"
		})
	}},
}

func TestReviewTheJudgeOfTheStarts(t *testing.T) {
	for name, x := range reviewAttacks {
		t.Run(strings.ReplaceAll(name, " ", "-"), func(t *testing.T) {
			es := madeUpStarts(t, x.c, 12)
			x.do(t, es)
			if v := JudgeStarts(es, nil)[0]; v.Verdict == Pass {
				t.Errorf("PASS:\n%s", startSaidOf(v))
			}
		})
	}
}

// TestReviewRefusedWithTrimHasAVerdict: the volume could not even be looked at after the cut. That
// is a FAIL, and no end of the judge.
func TestReviewRefusedWithTrimHasAVerdict(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			t.Errorf("the judge ends with %v", r)
		}
	}()
	es := madeUpStarts(t, startTrim, 12)
	es[3].Results[0].Outcome, es[3].Results[0].At = OutcomeRefused, -1
	es[3].Results[0].Start = &StartResult{}
	if v := JudgeStarts(es, nil)[0]; v.Verdict != Fail {
		t.Error(startSaidOf(v))
	}
}

// TestReviewAllStartCases: a run that was asked for more says PASS on all after its counter-test
// alone; power-cut-vm.sh leaves this verdict.txt when the next case stops.
func TestReviewAllStartCases(t *testing.T) {
	es := madeUpStarts(t, startCounter, 1)
	es[0].Results[0].Outcome, es[0].Results[0].At = OutcomeLost, 3
	vs, err := JudgeStartRun(writeStarts(t, es...), []int{startCounter})
	if err != nil {
		t.Fatal(err)
	}
	if v := vs[len(vs)-1]; v.Verdict == Pass && v.Name == "all start cases" {
		t.Errorf("%s %s, and not one of the five cases was judged", v.Verdict, v.Name)
	}
}
