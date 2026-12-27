package powercut

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/oldspace"
)

// The verdict on the start cases, one for each. A lost acknowledged byte, a start that was
// refused after the cut, or evidence that went is a FAIL in every round, also in one that does
// not count. Anything that nobody can know, or that is not as the case wants it, is never a PASS.

// startNeed is what a case has to show. each is the least number of rounds for every kind of
// round, by the names that kinds gives.
type startNeed struct {
	what    string
	samples int
	each    map[string]int
}

var startNeeds = map[int]startNeed{
	startReplay:    {"a cut in the replay, before LAST", 8, map[string]int{firstHalf: 2, secondHalf: 2}},
	startAfterLast: {"a cut 0 to 10 s after LAST, then an older journal", 8, map[string]int{"up to 1.5 s after LAST": 1, "1.5 to 5.5 s after LAST": 2, "later": 2, afterMake: 2, afterChange: 2, indexSpoke: 3}},
	startStop:      {"a cut in a clean stop, then an older journal", 8, map[string]int{pointCommit: 3, pointStopped: 3, indexSpoke: 5}},
	startRemoval:   {"a cut in the removal of an old workspace", 8, map[string]int{"without a quota": 4, "removal at the quota": 2, "replay at the quota": 2, notRenamed: 1, servedFull: 1}},
	startTrim:      {"trim set on a volume that ran without it", 8, map[string]int{pointFirst: 4, pointRedo: 2, pointNext: 2}},
	startCounter:   {"the counter-test: sync=disabled has to lose acknowledged bytes", 1, nil},
}

const (
	firstHalf   = "in the first half of the replay"
	secondHalf  = "in the second half"
	notRenamed  = "a removal that began without its rename, which the quota refused"
	servedFull  = "a replay at the quota whose daemon served"
	afterMake   = "while files were made"
	afterChange = "while files were changed"
	indexSpoke  = "the index itself named what the older journal lacks"

	saidAhead = "the journal has lost its end"
	// saidUnread: the index of a workspace does not read, or it has none.
	saidUnread = "it cannot be compared with the journal"
	// saidOperation: the last operation of the index, and not the directory of an object.
	saidOperation = "that this workspace knows: operation "
)

// startJudge collects one case.
type startJudge struct {
	c                       int
	samples                 int
	kinds                   map[string]int
	failures, holes, rounds []string
	boots                   map[string]int
	numbers                 []int // of the rounds, and the last of them
	last                    int
	lost                    int // rounds that lost acknowledged commands
}

// JudgeStarts gives a verdict for each start case that is in the rounds, and for each of
// asked that is not. The rounds must be of one run.
func JudgeStarts(rounds []RoundEvidence, asked []int) (out []Verdict) {
	cases := map[int]*startJudge{}
	of := func(c int) *startJudge {
		if cases[c] == nil {
			cases[c] = &startJudge{c: c, kinds: map[string]int{}, boots: map[string]int{}}
		}
		return cases[c]
	}
	for _, c := range asked {
		of(c)
	}
	for _, e := range rounds {
		if j, ok := e.start(); ok {
			of(j.Start.Case).round(e, j)
		}
	}
	for _, c := range slices.Sorted(maps.Keys(cases)) {
		t := cases[c]
		for n := 1; n <= t.last; n++ {
			if !slices.Contains(t.numbers, n) {
				t.holes = append(t.holes, fmt.Sprintf("round %d is not in the evidence", n))
			}
		}
		v := t.verdict()
		if c == startCounter {
			v = countered(v, t.lost)
		}
		out = append(out, v)
	}
	return out
}

// countered turns the verdict of the counter-test round: with sync=disabled a cut takes
// acknowledged bytes, so a judge that sees anything has to say FAIL, and for that reason.
func countered(v Verdict, lost int) Verdict {
	said := v.Verdict
	switch {
	case said == Fail && lost > 0:
		v.Verdict = Pass
	case said == Pass:
		v.Verdict = Fail
	default:
		v.Verdict = Inconclusive
	}
	v.Why = append(v.Why, fmt.Sprintf("the judge said %s of this round, and has to say FAIL for the lost commands", said))
	return v
}

// start is the job of a start case in the round.
func (e RoundEvidence) start() (Job, bool) {
	i := slices.IndexFunc(e.Round.Jobs, func(j Job) bool { return j.Start != nil })
	if i < 0 {
		return Job{}, false
	}
	return e.Round.Jobs[i], true
}

func (t *startJudge) verdict() Verdict {
	need := startNeeds[t.c]
	v := Verdict{Name: startCase(t.c), Verdict: Pass, Why: slices.Concat([]string{need.what}, t.failures, t.holes, t.rounds)}
	v.Why = append(v.Why, fmt.Sprintf("%d rounds count, %d needed", t.samples, need.samples))
	if t.samples < need.samples || len(t.holes) > 0 {
		v.Verdict = Inconclusive
	}
	for _, k := range slices.Sorted(maps.Keys(need.each)) {
		v.Why = append(v.Why, fmt.Sprintf("%s: %d rounds, %d needed", k, t.kinds[k], need.each[k]))
		if t.kinds[k] < need.each[k] {
			v.Verdict = Inconclusive
		}
	}
	if len(t.failures) > 0 {
		v.Verdict = Fail
	}
	return v
}

// round judges one round: what was lost first, then whether it counts.
func (t *startJudge) round(e RoundEvidence, j Job) {
	at := fmt.Sprintf("round %d", e.Round.Number)
	t.numbers, t.last = append(t.numbers, e.Round.Number), max(t.last, e.Round.Number)
	fail := func(why string) { t.failures = append(t.failures, at+": "+why) }
	hole := func(why string) { t.holes = append(t.holes, at+": "+why) }
	if fault, unknown := e.startDied(j); fault != "" {
		fail("the daemon failed while the machine ran: " + fault)
	} else if unknown != "" {
		hole("the daemon or its set-up failed: " + unknown)
	}
	i := slices.IndexFunc(e.Results, func(r Result) bool { return r.Job == j.Name })
	if i < 0 || e.Results[i].Start == nil {
		if e.uncut() {
			t.rounds = append(t.rounds, at+" was never cut: "+e.Acks.Ended)
		} else {
			hole("no result: nobody knows what the cut left")
		}
		return
	}
	r := e.Results[i]
	if e.Acks == nil {
		hole("no log of the acknowledgements")
	} else if want := e.Acks.Count[j.Name]; !keeps(r, want) {
		if r.Outcome == OutcomeLost {
			t.lost++
		}
		fail(fmt.Sprintf("outcome %q, state after %d commands, %d acknowledged: %s", r.Outcome, r.At, want, r.Error))
	}
	for _, why := range slices.Concat(e.went(j, *r.Start), e.broke(j, r)) {
		fail(why)
	}
	for _, why := range slices.Concat(r.Start.unsure(j), e.doubts(j, r)) {
		hole(why)
	}
	fell, kinds, why := e.fell(j, r)
	if why == "" {
		why = t.sameBoot(e)
	}
	if why != "" {
		t.rounds = append(t.rounds, fmt.Sprintf("%s does not count: %s (it fell %s)", at, why, fell))
		return
	}
	t.samples++
	for _, k := range kinds {
		t.kinds[k]++
	}
	t.rounds = append(t.rounds, fmt.Sprintf("%s fell %s", at, fell))
}

// startDied is diedByItself for a start case.
func (e RoundEvidence) startDied(j Job) (fault, unknown string) {
	j.Kind = KindDaemon
	return e.diedByItself(j)
}

// sameBoot: a boot ends once, so a second round with it is a copy.
func (t *startJudge) sameBoot(e RoundEvidence) string {
	if n, ok := t.boots[e.Cut.BootBefore]; ok {
		return fmt.Sprintf("it has the cut of round %d: copied evidence", n)
	}
	t.boots[e.Cut.BootBefore] = e.Round.Number
	return ""
}

func (x Space) name() string {
	if x.Marker == "" {
		return "no marker"
	}
	return x.Marker
}

// free says whether the next start with the key may remove x, by the rule of
// docs/spec/Durability/06-old-workspaces.md. It is written here again and asks no product
// code, so that a fault there is seen.
func (l Look) free(x Space, journal string, since uint64) bool {
	begun := x.Marker == oldspace.Removing || !x.Progress && x.Marker != ""
	switch {
	case x.Marker == "" || strings.Contains(x.Marker, "+") || l.Reuse != "":
		return false
	case journal == journalOlder && x.Number >= since:
		// Every workspace from that start on knows more than this journal. But one that LAST does not
		// name and that was killed in its replay may know nothing yet, and of one whose removal
		// began, with the right journal, the index can be gone.
		return begun || x.Marker == oldspace.Starting && x.ID != l.Last
	case x.Marker != oldspace.Marker || begun:
		return true
	}
	// It was killed. A later clean stop frees it, and so does a later kill.
	return slices.ContainsFunc(l.Spaces, func(o Space) bool {
		return o.Number > x.Number && (o.Marker == oldspace.Stopped || o.Marker == oldspace.Marker)
	})
}

// unsure names what a case expects of the starts after the cut and did not see. Nothing is
// lost by it, but it is no PASS.
func (s StartResult) unsure(j Job) (out []string) {
	if j.Start.removes() && !slices.ContainsFunc(s.Cut.Spaces, func(x Space) bool { return x.Marker == "" && x.Files > 0 }) {
		out = append(out, "the workspace without a marker, which is there from the beginning, was not seen after the cut")
	}
	for i, step := range s.Steps {
		if step.Error != "" {
			out = append(out, fmt.Sprintf("start %d (journal: %s): %s", i+1, step.Journal, step.Error))
		}
		if !step.Swept {
			out = append(out, fmt.Sprintf("start %d did not say that it had looked at the old workspaces", i+1))
		}
	}
	if len(s.Steps) == 0 {
		return append(out, "no start after the cut")
	}
	last := s.Steps[len(s.Steps)-1].After
	for _, x := range s.leftOver(j) {
		out = append(out, fmt.Sprintf("the workspace %s (%s) was free to go before the last start, and is still there after it", x.ID, x.name()))
	}
	for _, x := range s.Cut.Spaces {
		_, there := last.of(x.ID)
		if there && j.Start.removes() && (x.Marker == oldspace.Starting || x.Marker == oldspace.Removing) {
			out = append(out, fmt.Sprintf("the workspace %s (%s) of the cut is still there after the last start", x.ID, x.Marker))
		}
	}
	return out
}

// seen is the last thing of that kind that the round saw.
func (e RoundEvidence) seen(what string) (Seen, bool) {
	for i := len(e.Acks.Seen) - 1; i >= 0; i-- {
		if e.Acks.Seen[i].What == what {
			return e.Acks.Seen[i], true
		}
	}
	return Seen{}, false
}

// fell says where the cut fell, of which kinds the round is, and why it does not count ("" if
// it does). It needs what the round saw and what the disk has: neither alone is enough.
func (e RoundEvidence) fell(j Job, r Result) (fell string, kinds []string, why string) {
	fell = "nobody knows where"
	if why = unfit(e); why != "" {
		return fell, nil, why
	}
	if m, missed := e.missed(j); missed {
		return "nowhere in particular", nil, "it missed its point: " + m.Error
	}
	if !e.held(j) {
		return fell, nil, "it did not stand at its point"
	}
	switch j.Start.Case {
	case startReplay:
		return e.fellInReplay(j, r)
	case startAfterLast, startCounter:
		return e.fellAfterLast(j, r)
	case startStop:
		return e.fellInStop(j, r)
	case startRemoval:
		return e.fellInRemoval(j, r)
	}
	return e.fellWithTrim(j, r)
}

// since is the time from what the round saw to the end of the machine.
func (e RoundEvidence) since(s Seen) string {
	return fmt.Sprintf("%.1f s", float64(e.Cut.GoneMS-s.AtMS)/1000)
}

func (e RoundEvidence) fellInReplay(j Job, r Result) (string, []string, string) {
	starting, a := e.seen(seenStarting)
	held, b := e.seen(seenHeld)
	if !a || !b {
		return "nobody knows where", nil, "it did not say how far the replay was"
	}
	fell := fmt.Sprintf("in the replay, held at %s, %s after the workspace came", held.Of, e.since(starting))
	x, there := r.Start.Cut.of(starting.Of)
	switch {
	case r.Start.Cut.Last == starting.Of:
		return fell, nil, "LAST names the workspace of the cut"
	case !there || x.Marker != oldspace.Starting:
		return fell, nil, "the workspace of the cut is not there with STARTING"
	}
	var made, all int
	if _, err := fmt.Sscanf(held.Of, "%d of %d objects", &made, &all); err != nil || made >= all {
		return fell, nil, "the replay was at its end, or nobody knows how far"
	}
	if 2*made < all {
		return fell, []string{firstHalf}, ""
	}
	return fell, []string{secondHalf}, ""
}

func (e RoundEvidence) fellAfterLast(j Job, r Result) (string, []string, string) {
	last, ok := e.seen(seenLast)
	if !ok {
		return "nobody knows where", nil, "it did not see LAST"
	}
	ms := e.Cut.GoneMS - last.AtMS
	x, _ := r.Start.Cut.of(last.Of)
	fell := fmt.Sprintf("%s after LAST, %d commands acknowledged; the workspace has the marker %q", e.since(last), e.Acks.Count[j.Name], x.name())
	if r.Start.Cut.Last != last.Of {
		return fell, nil, "the new LAST was not on the disk yet"
	}
	if j.Start.Case == startCounter {
		return fell, nil, ""
	}
	spoke, why := r.Start.ahead(last.Of)
	if why != "" {
		return fell, nil, why
	}
	kinds := append(spoke, "later")
	switch {
	case ms <= 1500:
		kinds[len(kinds)-1] = "up to 1.5 s after LAST"
	case ms <= 5500:
		kinds[len(kinds)-1] = "1.5 to 5.5 s after LAST"
	}
	switch {
	case e.Acks.Count[j.Name] == 0:
	case j.Start.Mode == modeMake:
		kinds = append(kinds, afterMake)
	default:
		kinds = append(kinds, afterChange)
	}
	return fell + "; " + asked(spoke), kinds, ""
}

func asked(spoke []string) string {
	if len(spoke) > 0 {
		return "with the older journal it stayed, and its index said why"
	}
	return "with the older journal it stayed, and an object said why"
}

// ahead: with the older journal the workspace of the cut stayed, and the log said that the
// journal has lost its end. That it stayed, went asks.
func (s StartResult) ahead(id string) (spoke []string, why string) {
	starts := 0
	said := false
	for _, step := range s.Steps {
		if step.Journal != journalOlder {
			continue
		}
		starts++
		for _, line := range step.Said {
			if strings.Contains(line, saidAhead) && strings.Contains(line, "workspace="+id) {
				said = true
				if strings.Contains(line, saidOperation) {
					spoke = []string{indexSpoke}
				}
			}
		}
	}
	if starts < 2 || !said {
		return nil, fmt.Sprintf("in %d starts with the older journal the log did not say that the journal has lost its end", starts)
	}
	return spoke, ""
}

func (e RoundEvidence) fellInStop(j Job, r Result) (string, []string, string) {
	want, marker := seenCommit, oldspace.Marker
	fell := "in the clean stop, between a commit and STOPPED"
	if j.Point == pointStopped {
		want, marker = seenStopped, oldspace.Stopped
	}
	s, ok := e.seen(want)
	if !ok {
		return "nobody knows where", nil, "it did not say how far the stop was"
	}
	if j.Point == pointStopped {
		fell = e.since(s) + " after STOPPED"
	}
	x, _ := r.Start.Cut.of(s.Of)
	if x.Marker != marker {
		return fell, nil, fmt.Sprintf("the workspace of the cut has the marker %q", x.name())
	}
	spoke, why := r.Start.ahead(s.Of)
	if why != "" {
		return fell, nil, why
	}
	return fell + "; " + asked(spoke), append(spoke, j.Point), ""
}

func (e RoundEvidence) fellInRemoval(j Job, r Result) (string, []string, string) {
	kind := map[string]string{"": "without a quota", quotaRemoval: "removal at the quota", quotaReplay: "replay at the quota"}[j.Start.Quota]
	if _, low := e.seen(seenQuota); j.Start.Quota != "" && !low {
		return "nobody knows where", nil, "it did not say that the quota fell"
	}
	starting, ok := e.seen(seenStarting)
	if !ok {
		return "nobody knows where", nil, "it did not say which workspace is new"
	}
	// At the quota LAST may stay as it was, if the daemon says so.
	for _, what := range []string{seenRefused, seenStays} {
		if s, ok := e.seen(what); ok {
			fell := fmt.Sprintf("behind a start at the quota (%s): %.200s", what, s.Of)
			switch {
			case r.Start.Cut.Last == starting.Of || s.Of == "":
				return fell, nil, "LAST names the new workspace all the same"
			case j.Start.Quota != quotaReplay:
				return fell, nil, "there was no removal to cut"
			case what == seenRefused && !e.forSpace():
				return fell, nil, "the start was refused, and not for want of space"
			case what == seenStays:
				return fell, []string{kind, servedFull}, ""
			}
			return fell, []string{kind}, ""
		}
	}
	old, a := e.seen(seenRemoval)
	held, b := e.seen(seenHeld)
	if !a || !b {
		return "nobody knows where", nil, "it did not say how far the removal was"
	}
	fell := fmt.Sprintf("in the removal, held when %s, %s", held.Of, kind)
	x, there := r.Start.Cut.of(old.Of)
	if !there {
		return fell, nil, "the old workspace is not there after the cut"
	} else if x.Marker != oldspace.Removing && x.Progress {
		return fell, nil, "the removal had not begun on the disk"
	}
	if r.Start.Cut.Last != starting.Of {
		return fell, nil, "LAST does not name the new workspace"
	}
	kinds := []string{kind}
	if j.Start.Quota != "" && x.Marker != oldspace.Removing {
		kinds = append(kinds, notRenamed)
	}
	if j.Start.Quota == quotaReplay {
		kinds = append(kinds, servedFull)
	}
	return fell, kinds, ""
}

func (e RoundEvidence) fellWithTrim(j Job, r Result) (string, []string, string) {
	if len(r.Start.Steps) == 0 {
		return "nobody knows where", nil, "no start after the cut"
	}
	taken := r.Start.Steps[0].Taken
	if strings.HasPrefix(taken, "unknown") || taken == "" {
		return "nobody knows where", nil, "the log does not say how the kept store was taken: " + taken
	}
	if j.Point == pointRedo {
		held, ok := e.seen(seenHeld)
		if !ok {
			return "nobody knows where", nil, "it did not say how far the start was"
		}
		return "in the second start with trim: " + held.Of + "; then " + taken, []string{j.Point}, ""
	}
	reuse, ok := e.seen(seenReuse)
	if !ok {
		return "nobody knows where", nil, "it did not see REUSE"
	}
	which := "first"
	if j.Point == pointNext {
		which = "second"
	} else if _, whole := e.seen(seenWhole); !whole {
		return "nobody knows where", nil, "the volume was not one that ran without trim"
	}
	if _, missed := e.seen(seenMissed); missed && j.Point == pointFirst {
		return "nobody knows where", nil, "an attempt before it missed the point, so this was not the first start with trim"
	}
	if r.Start.Cut.Reuse != reuse.Of {
		return "nobody knows where", nil, "the new REUSE was not on the disk yet"
	}
	return fmt.Sprintf("%s after REUSE of the %s start with trim, %d commands acknowledged; then %s", e.since(reuse), which, e.Acks.Count[j.Name], taken), []string{j.Point}, ""
}
