package powercut

import (
	"reflect"
	"slices"
	"testing"
)

// TestTheSpreadOfTheStarts: the cuts of the cases that ask for it lie over ten seconds, early
// in the run too, as ZFS writes a group of changes every five.
func TestTheSpreadOfTheStarts(t *testing.T) {
	for c := 1; c <= startCases; c++ {
		for _, n := range []int{6, 12} {
			var at, parts []int
			for i := 1; i <= n; i++ {
				p, _ := startPlanOf(c, i, nil)
				at, parts = append(at, p.PauseMS+p.AfterMS), append(parts, p.Part)
			}
			if d := slices.Max(at) - slices.Min(at); d < 8000 || n == 12 && d < 10_000 {
				t.Errorf("case %d: %d rounds lie over %d ms", c, n, d)
			}
			if d := slices.Max(parts) - slices.Min(parts); (c == startReplay || c == startRemoval) && d < 60 {
				t.Errorf("case %d: %d rounds are held within %d %%", c, n, d)
			}
		}
	}
}

func deepCopy(m map[string][]byte) map[string][]byte {
	c := map[string][]byte{}
	for name, b := range m {
		c[name] = slices.Clone(b)
	}
	return c
}

// TestTheScriptOfAStart: the plan alone says what the volume holds, a change makes no new
// file, and a state in front of the acknowledged commands is a loss.
func TestTheScriptOfAStart(t *testing.T) {
	p, _ := startPlanOf(startStop, 1, []Stretch{{modeBase, 20}, {modeChange, 30}, {modeMake, 7}, {modeChange, 9}})
	s := p.script(7)
	if other := p.script(7); !reflect.DeepEqual(s.model, other.model) || len(s.model) != 14 {
		t.Fatalf("the same script gives another volume, or %d files", len(s.model))
	}
	states := []map[string][]byte{deepCopy(s.model)}
	for range 13 + Window {
		s.Next(modeChange)
		states = append(states, deepCopy(s.model))
		if len(s.model) != 14 {
			t.Fatalf("a change left %d files of 14", len(s.model))
		}
	}
	p.Mode = modeChange
	for at, want := range map[int]string{12: OutcomeOK, 12 + Window: OutcomeOK, 11: OutcomeLost, 0: OutcomeLost, 13 + Window: OutcomeWrong} {
		if _, got, outcome, _ := p.find(7, 12, states[at]); outcome != want || want != OutcomeWrong && got != at {
			t.Errorf("the state after %d commands: %s at %d", at, outcome, got)
		}
	}
}

// TestTheNextRoundOfAStart goes on only from a volume that was found whole.
func TestTheNextRoundOfAStart(t *testing.T) {
	es := madeUpStarts(t, startAfterLast, 3)
	want := []Stretch{{modeBase, 2 * startFiles}, {modeChange, tailOps}, {modeMake, 10}, {modeChange, tailOps}, {modeChange, 10}, {modeChange, tailOps}}
	if got := es[2].Round.Jobs[0].Start.Past; !slices.Equal(got, want) {
		t.Errorf("round 3 goes on from %v", got)
	}
	if _, err := PlanStart("r", "/x", startAfterLast, 3, &es[0]); err == nil {
		t.Error("a round was left out")
	}
	if _, err := PlanStart("r", "/x", startAfterLast, 2, nil); err == nil {
		t.Error("round 2 without the one before")
	}
	if _, err := PlanStart("r", "/x", startStop, 2, &es[0]); err == nil {
		t.Error("the volume of another case")
	}
	es[1].Results[0].Outcome = OutcomeLost
	if _, err := PlanStart("r", "/x", startAfterLast, 3, &es[1]); err == nil {
		t.Error("a volume that lost commands")
	}
}

// TestAVolumeLastsTwelveRounds: a volume without trim takes 14,336 operations, and one that is full
// refuses the change after the cut, which looks like a fault of the start (runs r6 and r7).
func TestAVolumeLastsTwelveRounds(t *testing.T) {
	if used := mostFiles * (4 + 12*2*2); used > 14336*95/100 {
		t.Errorf("%d files use %d operations in 12 rounds", mostFiles, used)
	}
	if startFiles > mostFiles {
		t.Error(startFiles, mostFiles)
	}
	if _, err := PlanStartFiles("r", "/x", startReplay, 1, mostFiles, nil); err != nil {
		t.Error(err)
	}
	if _, err := PlanStartFiles("r", "/x", startReplay, 1, mostFiles+1, nil); err == nil {
		t.Error("more files than a volume can carry")
	}
	if _, err := PlanStart("r", "/x", startTrim, startRounds+1, nil); err == nil {
		t.Error("a round that no volume lasts for")
	}
}
