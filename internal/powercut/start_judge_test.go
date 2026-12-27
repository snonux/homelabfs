package powercut

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/oldspace"
)

// madeUpStarts is evidence of n rounds of a start case that count, each with the plan of the
// tool. In it "bare" has no marker, "old" ran before the round and "new" was cut.
func madeUpStarts(t *testing.T, c, n int) (out []RoundEvidence) {
	t.Helper()
	var before *RoundEvidence
	for i := 1; i <= n; i++ {
		r, err := PlanStart("o55-20270101-r1", "/x", c, i, before)
		if err == nil {
			err = r.Validate()
		}
		if err != nil {
			t.Fatal(err)
		}
		e := madeUpStart(r)
		out, before = append(out, e), &e
	}
	return out
}

func madeUpStart(r Round) RoundEvidence {
	n, j := r.Number, r.Jobs[0]
	p := *j.Start
	e := RoundEvidence{Round: r,
		Acks: &Acks{Count: map[string]int{startJob: 10, "control.0": 100}, Held: map[string]int64{startJob: 40}, CutAsked: true, Ended: EndedByCut, Daemon: map[string]string{startJob: stateStarts}},
		Cut:  &Cut{PID: 100 + n, Start: "s", AskedMS: 50_000, GoneMS: 50_100, BootBefore: fmt.Sprint("boot ", p.Case, n), BootAfter: fmt.Sprint("boot ", p.Case, n+1)}}
	cut := cutOf(&e, j, p)
	res := Result{Job: startJob, Outcome: OutcomeOK, Logged: 10, At: 10, Start: &StartResult{Cut: cut, Since: 2, Steps: stepsOf(p, cut)}}
	e.Results = []Result{res, {Job: "control", Outcome: OutcomeOK, Streams: []Stream{{Key: "control.0", Logged: 100, Whole: 30}}}}
	return e
}

func madeUpSpace(id, marker string, number uint64) Space {
	return Space{id, marker, number, true, 9, 900}
}

// cutOf is what a cut at the job's point leaves, and puts into e what the round saw.
func cutOf(e *RoundEvidence, j Job, p StartPlan) Look {
	see := func(what, of string) { e.Acks.Seen = append(e.Acks.Seen, Seen{50_000 - int64(p.AfterMS), what, of}) }
	space := madeUpSpace
	before, _ := json.Marshal(Look{Last: "old", First: 1, Spaces: []Space{space("bare", "", 0), space("old", oldspace.Stopped, 2)}})
	see(seenFound, string(before))
	cut := Look{Last: "new", First: 1, Spaces: []Space{space("bare", "", 0), space("old", oldspace.Stopped, 2), space("new", oldspace.Marker, 3)}}
	see(seenStarting, "new")
	switch j.Point {
	case pointReplay:
		see(seenHeld, fmt.Sprintf("%d of 100 objects", p.Part))
		cut.Last, cut.Spaces[2].Marker = "old", oldspace.Starting
	case pointLast:
		see(seenLast, "new")
	case pointServed:
		see(seenLast, "new")
		see(seenServes, "new")
	case pointCommit:
		see(seenServes, "new")
		see(seenCommit, "new")
	case pointStopped:
		see(seenServes, "new")
		see(seenStopped, "new")
		cut.Spaces[2].Marker = oldspace.Stopped
	case pointRemoval:
		if p.Quota != "" {
			see(seenQuota, "0 bytes")
		}
		see(seenHeld, "1 of 9 groups of objects are gone")
		see(seenRemoval, "old")
		cut.Spaces[1].Marker = oldspace.Removing
		if p.Quota != "" && p.Slack <= 256<<10 { // so little that the quota refuses the rename too
			cut.Spaces[1].Marker, cut.Spaces[1].Progress = oldspace.Stopped, false
		}
	case pointFirst, pointRedo, pointNext:
		see(seenWhole, "")
		see(seenHeld, "it")
		see(seenReuse, "new")
		see(seenKilled, "new")
		cut.Reuse = "new"
	}
	return cut
}

// stepsOf are the starts after such a cut.
func stepsOf(p StartPlan, cut Look) (steps []Step) {
	space := madeUpSpace
	if p.exchanged() {
		stood := cut
		stood.Spaces = append(slices.Clone(cut.Spaces), space("older", oldspace.Stopped, 4))
		for range 2 {
			steps = append(steps, Step{Journal: journalOlder, Served: true, Swept: true, After: stood,
				Said: []string{"ERROR " + saidAhead + " workspace=new error=\"the journal does not have all " + saidOperation + "9\""}})
		}
	}
	after := cut
	if p.removes() {
		after = Look{Last: "next", First: 1, Spaces: []Space{space("bare", "", 0), space("next", oldspace.Stopped, 5)}}
		if p.Case == startRemoval { // it was killed, and no clean stop came after it yet
			after.Spaces = append(after.Spaces, cut.Spaces[2])
		}
	}
	steps = append(steps, Step{Journal: journalCut, Trim: !p.removes(), Served: true, Swept: true, Taken: "reused", After: after})
	return steps
}

func startSaidOf(v Verdict) string { return v.Verdict + " " + strings.Join(v.Why, "\n  ") }

// TestTwelveRoundsOfAStartPass: the rounds that the tool plans are enough for every case, and
// eight of one kind are not.
func TestTwelveRoundsOfAStartPass(t *testing.T) {
	for c := 1; c <= startCases; c++ {
		if v := JudgeStarts(madeUpStarts(t, c, 12), []int{c}); len(v) != 1 || v[0].Verdict != Pass {
			t.Errorf("case %d: %s", c, startSaidOf(v[0]))
		}
		if v := JudgeStarts(madeUpStarts(t, c, 7), nil)[0]; v.Verdict != Inconclusive {
			t.Errorf("case %d with 7 rounds: %s", c, startSaidOf(v))
		}
		if v := JudgeStarts(nil, []int{c})[0]; v.Verdict != Inconclusive {
			t.Errorf("case %d without a round: %s", c, startSaidOf(v))
		}
	}
}

// startChange is one change of good evidence, and what the judge has to say of it.
type startChange struct {
	c, i int // the case, and which of its rounds is changed
	do   func(e *RoundEvidence)
	want string
	why  string
}

func startOf(e *RoundEvidence) *StartResult { return e.Results[0].Start }

// without takes a workspace away from the look after a step.
func without(e *RoundEvidence, step int, id string) {
	l := &startOf(e).Steps[step].After
	l.Spaces = slices.DeleteFunc(slices.Clone(l.Spaces), func(s Space) bool { return s.ID == id })
}

var startLosses = map[string]startChange{
	"a lost command":    {2, 3, func(e *RoundEvidence) { e.Results[0].Outcome, e.Results[0].At = OutcomeLost, 9 }, Fail, "state after 9 commands, 10 acknowledged"},
	"a state too early": {1, 3, func(e *RoundEvidence) { e.Results[0].At = 9 }, Fail, "10 acknowledged"},
	"a refused start":   {5, 3, func(e *RoundEvidence) { e.Results[0].Outcome = OutcomeRefused }, Fail, OutcomeRefused},
	"the cut workspace went with the older journal": {2, 3, func(e *RoundEvidence) { without(e, 1, "new") }, Fail, "evidence went: the workspace new"},
	"in the first start already":                    {2, 3, func(e *RoundEvidence) { without(e, 0, "new"); without(e, 1, "new") }, Fail, "after start 1"},
	"the one before it went with the older journal": {3, 2, func(e *RoundEvidence) { without(e, 1, "old") }, Fail, "evidence went: the workspace old"},
	"the workspace without a marker went":           {1, 3, func(e *RoundEvidence) { without(e, 0, "bare") }, Fail, "evidence went: the workspace bare"},
	"it lost a file":                                {4, 3, func(e *RoundEvidence) { startOf(e).Steps[0].After.Spaces[0].Files-- }, Fail, "lost a part"},
	"a removal of it began": {4, 3, func(e *RoundEvidence) {
		startOf(e).Steps[0].After.Spaces[0].Progress = false
		startOf(e).Cut.Spaces[0].Progress = true
	}, Fail, "lost a part"},
	"a workspace went without the key":                 {5, 3, func(e *RoundEvidence) { without(e, 0, "old") }, Fail, "evidence went: the workspace old"},
	"a loss in a round that was cut nobody knows when": {2, 3, func(e *RoundEvidence) { e.Cut = nil; e.Results[0].At = 3 }, Fail, "10 acknowledged"},
	"a command failed":                                 {2, 3, func(e *RoundEvidence) { e.Acks.Errors = []string{"E old " + commandFailed + "4: gone"} }, Fail, "the daemon failed while the machine ran: command 4"},
}

var startHoles = map[string]startChange{
	"the log says nothing of the lost end": {2, 3, func(e *RoundEvidence) { startOf(e).Steps[0].Said, startOf(e).Steps[1].Said = nil, nil }, Inconclusive, "the log did not say"},
	"of another workspace": {2, 3, func(e *RoundEvidence) {
		startOf(e).Steps[0].Said[0] = saidAhead + " workspace=old"
		startOf(e).Steps[1].Said = nil
	}, Inconclusive, "the log did not say"},
	"a start with the older journal failed": {2, 3, func(e *RoundEvidence) { startOf(e).Steps[1].Error = "no" }, Inconclusive, "start 2 (journal: older): no"},
	"the removal did not end":               {4, 3, func(e *RoundEvidence) { startOf(e).Steps[0].Swept = false }, Inconclusive, "had looked at"},
	"the workspace of the replay stays":     {1, 3, func(e *RoundEvidence) { startOf(e).Steps[0].After = startOf(e).Cut }, Inconclusive, "still there after the last start"},
	"no workspace without a marker": {1, 3, func(e *RoundEvidence) {
		dropSpace(&startOf(e).Cut, "bare")
		dropSeen(e, seenFound)
		addSeen(e, seenFound, "{}")
	}, Inconclusive, "from the beginning"},
	"it went in the round itself":             {1, 3, func(e *RoundEvidence) { dropSpace(&startOf(e).Cut, "bare") }, Fail, "evidence went: the workspace bare (no marker) is gone in the round itself"},
	"the daemon did not start":                {2, 3, func(e *RoundEvidence) { e.Acks.Errors = []string{"E old no room"} }, Inconclusive, "the daemon or its set-up failed: no room"},
	"no result":                               {1, 3, func(e *RoundEvidence) { e.Results = nil }, Inconclusive, "nobody knows what the cut left"},
	"no acknowledgements":                     {1, 3, func(e *RoundEvidence) { e.Acks = nil }, Inconclusive, "no log"},
	"a round is not there":                    {1, 3, func(e *RoundEvidence) { e.Round.Number = 14 }, Inconclusive, "round 4 is not in the evidence"},
	"it missed its point":                     {1, 3, func(e *RoundEvidence) { e.Acks.Missed = map[string]Miss{startJob: {Error: "too fast"}} }, "", "missed its point: too fast"},
	"it did not stand":                        {1, 3, func(e *RoundEvidence) { e.Acks.Held = nil }, "", "did not stand"},
	"a blunt cut":                             {1, 3, func(e *RoundEvidence) { e.Results[1].Streams[0].Whole = 100 }, "", "blunt"},
	"the machine went on":                     {1, 3, func(e *RoundEvidence) { e.Cut.BootAfter = e.Cut.BootBefore }, "", "boot identity"},
	"the cut of another round":                {1, 3, func(e *RoundEvidence) { e.Cut.BootBefore = "boot 1 1" }, "", "copied evidence"},
	"LAST names the new one before the point": {1, 3, func(e *RoundEvidence) { startOf(e).Cut.Last = "new" }, "", "LAST names the workspace of the cut"},
	"the disk had no STARTING":                {1, 3, func(e *RoundEvidence) { startOf(e).Cut.Spaces[2].Marker = oldspace.Marker }, "", "not there with STARTING"},
	"STOPPED was not on the disk":             {3, 1, func(e *RoundEvidence) { startOf(e).Cut.Spaces[2].Marker = oldspace.Marker }, "", "has the marker"},
	"STOPPED was there already":               {3, 2, func(e *RoundEvidence) { startOf(e).Cut.Spaces[2].Marker = oldspace.Stopped }, "", "has the marker"},
	"the removal was not on the disk":         {4, 2, func(e *RoundEvidence) { startOf(e).Cut.Spaces[1].Marker = oldspace.Stopped }, "", "had not begun"},
	"nobody knows what was there before":      {1, 3, func(e *RoundEvidence) { dropSeen(e, seenFound) }, Inconclusive, "before its start"},
	"the first trim was not the first":        {5, 2, func(e *RoundEvidence) { addSeen(e, seenMissed, "too fast") }, "", "not the first start with trim"},
	"the quota never fell": {4, 1, func(e *RoundEvidence) {
		e.Acks.Seen = slices.DeleteFunc(e.Acks.Seen, func(s Seen) bool { return s.What == seenQuota })
	}, "", "the quota fell"},
	"the volume had been trimmed": {5, 2, func(e *RoundEvidence) {
		e.Acks.Seen = slices.DeleteFunc(e.Acks.Seen, func(s Seen) bool { return s.What == seenWhole })
	}, "", "ran without trim"},
	"nobody knows how the store was taken": {5, 2, func(e *RoundEvidence) { startOf(e).Steps[0].Taken = "" }, "", "how the kept store was taken"},
}

// TestTheJudgeOfTheStarts changes one round of good evidence. A loss is a FAIL. A hole makes
// the case INCONCLUSIVE; a round that says nothing does not count, and is named.
func TestTheJudgeOfTheStarts(t *testing.T) {
	for _, table := range []map[string]startChange{startLosses, startHoles} {
		for name, x := range table {
			es := madeUpStarts(t, x.c, 12)
			x.do(&es[x.i])
			v := JudgeStarts(es, nil)[0]
			if !strings.Contains(startSaidOf(v), x.why) {
				t.Errorf("%s: it does not say %q:\n%s", name, x.why, startSaidOf(v))
			}
			switch {
			case x.want != "" && v.Verdict != x.want:
				t.Errorf("%s: want %s, got %s", name, x.want, startSaidOf(v))
			case x.want == "" && !strings.Contains(startSaidOf(v), "11 rounds count"):
				t.Errorf("%s: the round counts all the same:\n%s", name, startSaidOf(v))
			}
			if x.want == "" { // the same in five rounds leaves too few
				es = madeUpStarts(t, x.c, 12)
				for i := range es {
					if es[i].Round.Jobs[0].Point == es[x.i].Round.Jobs[0].Point {
						x.do(&es[i])
					}
				}
				if v := JudgeStarts(es, nil)[0]; v.Verdict == Pass {
					t.Errorf("%s in every such round: %s", name, startSaidOf(v))
				}
			}
		}
	}
}

// TestLastOfAHeldStart: the start of round 1 is held right behind the rename of LAST, whose sync may
// not be over. It has not served, so nobody was promised that name: the round does not count.
func TestLastOfAHeldStart(t *testing.T) {
	es := madeUpStarts(t, startAfterLast, 12)
	startOf(&es[0]).Cut.Last = "old"
	if v := JudgeStarts(es, nil)[0]; v.Verdict != Pass || !strings.Contains(startSaidOf(v), "round 1 does not count: the new LAST was not on the disk yet") {
		t.Error(startSaidOf(v))
	}
}

// TestTheIndexHasToSpeak: rounds in which only an object said that the journal is short do not
// show that the synced index is there and reads.
func TestTheIndexHasToSpeak(t *testing.T) {
	es := madeUpStarts(t, startAfterLast, 12)
	for i := range es[:10] {
		for k := range startOf(&es[i]).Steps[:2] {
			startOf(&es[i]).Steps[k].Said = []string{saidAhead + " workspace=new error=\"object 1\""}
		}
	}
	if v := JudgeStarts(es, nil)[0]; v.Verdict != Inconclusive || !strings.Contains(startSaidOf(v), indexSpoke+": 2 rounds, 3 needed") {
		t.Error(startSaidOf(v))
	}
}

// TestTheCounterRound: the judge has to say FAIL for lost commands, and nothing else will do.
func TestTheCounterRound(t *testing.T) {
	for _, c := range []struct {
		outcome string
		at      int
		want    string
	}{{OutcomeLost, 3, Pass}, {OutcomeOK, 10, Fail}, {OutcomeRefused, -1, Inconclusive}, {OutcomeWrong, -1, Inconclusive}} {
		es := madeUpStarts(t, startCounter, 1)
		es[0].Results[0].Outcome, es[0].Results[0].At = c.outcome, c.at
		if v := JudgeStarts(es, nil)[0]; v.Verdict != c.want {
			t.Errorf("%s: want %s, got %s", c.outcome, c.want, startSaidOf(v))
		}
	}
	if v := JudgeStarts(nil, []int{startCounter})[0]; v.Verdict != Inconclusive {
		t.Error(startSaidOf(v))
	}
}

// writeStarts puts rounds of start cases into the folders that power-cut-vm.sh makes.
func writeStarts(t *testing.T, es ...RoundEvidence) string {
	t.Helper()
	dir := writeEvidence(t, nil)
	for _, e := range es {
		d := filepath.Join(dir, startCase(e.Round.Jobs[0].Start.Case), fmt.Sprintf("cut-%02d", e.Round.Number))
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		for name, v := range map[string]any{"round.json": e.Round, "acks.json": e.Acks, "cut.json": e.Cut, "verify.json": e.Results} {
			if err := WriteJSON(filepath.Join(d, name), v); err != nil {
				t.Fatal(err)
			}
		}
	}
	return dir
}

// TestJudgeStartRun reads the evidence from files: whole, with a field or a file less, and
// under the name of another case. judge reads the same rounds.
func TestJudgeStartRun(t *testing.T) {
	judged := func(name, want, why, dir string, asked ...int) {
		t.Helper()
		vs, err := JudgeStartRun(dir, asked)
		if err != nil {
			t.Fatal(name, err)
		}
		if v := vs[len(vs)-1].Verdict; v != want || !strings.Contains(said(vs), why) {
			t.Errorf("%s: %s, want %s because of %q:\n%s", name, v, want, why, said(vs))
		}
	}
	good := madeUpStarts(t, startTrim, 12)
	judged("whole", Pass, "PASS start-5", writeStarts(t, good...))
	judged("a case that never began", Inconclusive, "start-2 is INCONCLUSIVE", writeStarts(t, good...), startTrim, startAfterLast)
	judged("nothing", Inconclusive, "no round of a start case", writeStarts(t))

	dir := writeStarts(t, good...)
	if err := os.Rename(filepath.Join(dir, "start-5"), filepath.Join(dir, "start-1")); err != nil {
		t.Fatal(err)
	}
	judged("under another case", Inconclusive, "copied or renamed", dir, startTrim)

	dir = writeStarts(t, good...)
	at := filepath.Join(dir, "start-5", "cut-04", "verify.json")
	raw, err := os.ReadFile(at)
	if err != nil {
		t.Fatal(err)
	}
	putText(t, filepath.Dir(at), "verify.json", strings.Replace(string(raw), `"swept": true,`, "", 1))
	judged("a field is missing", Inconclusive, "swept is missing", dir)

	bad := madeUpStarts(t, startTrim, 12)
	bad[4].Results[0].Outcome, bad[4].Results[0].At = OutcomeLost, 2
	expect(t, "judge reads a loss there too", Fail, "FAIL start-5", writeStarts(t, bad...))
}
