package powercut

import (
	"fmt"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/failpoint"
)

// Verdicts.
const (
	Pass         = "PASS"
	Fail         = "FAIL"
	Inconclusive = "INCONCLUSIVE"
	// Counted is the verdict of a question that only counts (torn tails).
	Counted = "COUNTED"
)

// Verdict is the judgement of one question with its reasons.
type Verdict struct {
	Name    string   `json:"name"`
	Verdict string   `json:"verdict"`
	Why     []string `json:"why"`
}

// The least evidence for a PASS, fixed before any run (Power-cut.md section 4).
const needRounds = 8

// need is what one case has to show: samples, and at least each of them for
// every point (for the tear case: for every frame size).
type need struct {
	name    string
	samples int
	points  []string
	each    int
	// inStart is how many cuts have to fall into a start of the daemon.
	inStart int
}

// needs lists the cases that are asked for. A job of an opt-in group in the
// evidence asks for its whole group.
//
// Rounds with Trimmed have no plain start: they leave a trimmed volume. The plain case is
// asked for unless no round has one and Trimmed is there.
func needs(o Options, rounds []RoundEvidence) []need {
	plain := false
	for _, e := range rounds {
		for _, j := range e.Round.Jobs {
			o.Trim = o.Trim || slices.Contains([]string{CaseTrim, CasePace, CasePointer}, j.Case)
			o.Undo = o.Undo || j.Case == CaseUndo
			o.Trimmed = o.Trimmed || j.Case == CaseTrimmedStart || j.Case == CaseFirstTrim
			o.Daemon = o.Daemon || j.Case == CaseDaemon
			plain = plain || j.Case == CaseStart
		}
	}
	n := []need{
		{CaseWrite, 16, nil, 0, 0},
		{CaseCheckpoint, 8, checkpointPoints, 1, 0},
		{CaseRotation, 6, rotationPoints, 1, 0},
		{CaseTear, 96, []string{"tear4k", "tear66k", "tear1m"}, 24, 0},
	}
	if plain || !o.Trimmed {
		n = slices.Insert(n, 3, need{CaseStart, 6, startPoints, 1, 0})
	}
	if o.Trim {
		n = append(n, need{CaseTrim, 8, trimPoints, 1, 0}, need{CasePace, 8, pacePoints, 1, 0}, need{CasePointer, 8, pointerPoints, 8, 0})
	}
	if o.Undo {
		n = append(n, need{CaseUndo, 6, undoPoints, 1, 0})
	}
	if o.Trimmed {
		n = append(n, need{CaseTrimmedStart, 8, trimmedStartPoints, 1, 0}, need{CaseFirstTrim, 6, firstTrimPoints, 2, 0})
	}
	if o.Daemon {
		n = append(n, need{CaseDaemon, 8, daemonPoints, 4, 2})
	}
	return n
}

// tally collects what the rounds say about one case.
type tally struct {
	samples        int
	inStart        int // of them, cuts in a start of the daemon
	points         map[string]int
	stores, reused int
	// starts counts the start jobs of the rounds that were cut, passed those
	// that ended without standing at their point, because they rebuilt.
	// A daemon's volumes are not among them: its job never says that a start rebuilt.
	starts, passed int
	// wentOn counts the samples of a daemon whose two starts after the cut both went on from
	// the kept store, unasked those of a run that did not ask (neverAsked).
	wentOn, unasked int
	// findings are starts that did not reuse their store, or did not stand at
	// their point, and do not have a harmless reason for it.
	failures, findings, notes []string
	// blocks counts what stood in the blocks behind the harmless rebuilds.
	blocks map[string]int
}

type judge struct {
	cases map[string]*tally
	valid int
	// unfit names the rounds that do not count; holes names results that are
	// missing after a cut, behind which a loss could hide; findings are those of
	// all cases.
	unfit, holes, findings []string
	// frames counts the synced streams per job, torn those with half a
	// frame; volumes and tails do the same for volume jobs.
	frames, torn   map[string]int
	order          []string
	volumes, tails int
	tailNotes      []string
	left           map[string]*left
	// boots names the round that cut a boot, by its identity.
	boots map[string]string
	// unexplained counts the rebuilds that nothing shows to be harmless.
	unexplained int
}

// left is a volume that its own round does not open: how many acknowledgements
// it had at its cut (-1: no log), and the last round that starts it. here says
// that the round which wrote it is in the evidence.
type left struct {
	acked, opener int
	here          bool
	synced        syncedTo
}

// leftKey names a left volume and its opener's: a run never reuses a directory.
func leftKey(e RoundEvidence, job Job) string { return e.Round.Run + " " + job.Dir }

// findLeft pairs the left volumes with their openers, in any order of rounds.
func findLeft(rounds []RoundEvidence) map[string]*left {
	m := map[string]*left{}
	of := func(k string) *left {
		if m[k] == nil {
			m[k] = &left{acked: -1}
		}
		return m[k]
	}
	for _, e := range rounds {
		for _, job := range e.Round.Jobs {
			if job.Left {
				of(leftKey(e, job)).here = true
			}
			if job.Left && e.Acks != nil {
				of(leftKey(e, job)).acked = e.Acks.Count[job.Name]
				of(leftKey(e, job)).synced = e.Acks.syncedTo(job.Name)
			}
			// A round without a cut has no result for the volume it started.
			if job.Resume && !e.uncut() {
				l := of(leftKey(e, job))
				l.opener = max(l.opener, e.Round.Number)
			}
		}
	}
	return m
}

// JudgeCuts judges the cut rounds: one verdict per case, the count of torn
// tails and the verdict on all. A loss fails in every round, also in one that
// counts for nothing else. Rounds of several windows may be judged together.
func JudgeCuts(rounds []RoundEvidence, o Options) []Verdict {
	j := &judge{cases: map[string]*tally{}, frames: map[string]int{}, torn: map[string]int{}, left: findLeft(rounds), boots: map[string]string{}}
	cut := 0
	for _, e := range rounds {
		j.absent(e)
		j.refusals(e)
		if e.uncut() {
			j.withoutCut(e)
			continue
		}
		cut++
		j.round(e)
	}
	var out []Verdict
	all := Verdict{Name: "all", Verdict: Pass, Why: slices.Concat(j.findings, j.unfit, j.holes)}
	if j.valid < needRounds || len(j.holes)+len(j.findings) > 0 {
		all.Verdict = Inconclusive
	}
	all.Why = append(all.Why, fmt.Sprintf("%d of %d rounds count, %d needed", j.valid, cut, needRounds))
	if j.unexplained > 0 {
		all.Why = append(all.Why, fmt.Sprintf("%d rebuilds are not explained", j.unexplained))
	}
	for _, n := range needs(o, rounds) {
		v := j.verdict(n)
		out = append(out, v)
		if v.Verdict == Fail || v.Verdict == Inconclusive && all.Verdict == Pass {
			all.Verdict = v.Verdict
		}
		if v.Verdict != Pass {
			all.Why = append(all.Why, n.name+" is "+v.Verdict)
		}
	}
	return append(out, j.tornTails(), all)
}

func (j *judge) of(name string) *tally {
	t := j.cases[name]
	if t == nil {
		t = &tally{points: map[string]int{}, blocks: map[string]int{}}
		j.cases[name] = t
	}
	return t
}

// absent names evidence of the run that must have been there: the round that wrote
// what this one starts, and this one's log, without which nobody knows whether its
// start was refused. A later round that is not there leaves a left volume without
// its opener (round).
func (j *judge) absent(e RoundEvidence) {
	if e.Acks == nil {
		j.holes = append(j.holes, fmt.Sprintf("round %d has no acks.json", e.Round.Number))
	}
	for _, job := range e.Round.Jobs {
		if l := j.left[leftKey(e, job)]; job.Resume && (l == nil || !l.here) {
			j.holes = append(j.holes, fmt.Sprintf("round %d %s: the round that wrote this volume is not in the evidence", e.Round.Number, job.Name))
		}
	}
}

// refusals adds the starts that were refused under the recorder, and those that
// went through for no harmless reason. It holds for a round without a cut as well:
// its start job opened what the round before had cut. The next start may open the
// volume all the same: this one did not.
func (j *judge) refusals(e RoundEvidence) {
	for _, job := range e.Round.Jobs {
		fault, unknown := e.diedByItself(job)
		if fault != "" {
			t := j.of(job.Case)
			t.failures = append(t.failures, fmt.Sprintf("round %d %s: the daemon failed while the machine ran: %s", e.Round.Number, job.Name, fault))
		}
		if unknown != "" {
			j.holes = append(j.holes, fmt.Sprintf("round %d %s: the daemon or its set-up failed: %s", e.Round.Number, job.Name, unknown))
		}
		m, missed := e.missed(job)
		switch {
		case !job.starts() || !missed || m.Torn:
		case m.Error != "":
			t := j.of(job.Case)
			t.failures = append(t.failures, fmt.Sprintf("round %d %s: the start under the recorder was refused: %s", e.Round.Number, job.Name, m.Error))
		case !e.harmless(job, m.Why, m.Block, j.synced(e, job).against(m.Block)):
			j.finding(e, job, m.Why, m.Block)
		case m.Block != nil:
			j.of(job.Case).blocks[m.Block.Found]++
		case rewritten.MatchString(m.Why):
			j.unexplained++ // assumed, in an old run
		}
	}
}

// finding adds a start that did not reuse its store or passed its point for a
// reason that is not known to be harmless. Nothing is lost, for the start built its
// store again, but a fault may stand behind it, and a trimmed volume could not have
// been built again: never a PASS. A block with bytes that no lost write explains is
// a fault: FAIL.
func (j *judge) finding(e RoundEvidence, job Job, why string, b *BlockReport) {
	j.unexplained++
	if why == "" {
		why = "it went through and did not say why"
	}
	synced := j.synced(e, job)
	if rewritten.MatchString(why) {
		why += ": " + b.String()
		if synced.command > 0 {
			why += fmt.Sprintf("; its files were synced after the cut in command %d", synced.command)
		}
		if synced.frame > 0 && b != nil && b.RewrittenAt > 0 {
			why += fmt.Sprintf(", up to frame %d of the journal (command %d is frame %d)", synced.frame, b.Rewritten, b.RewrittenAt)
		}
		why += synced.undecided(b)
	}
	open := e.midRedo(job) && b != nil && (b.Found == BlockSince || b.Found == BlockMix)
	switch {
	case open:
		why += "; not decided: the start before this one was cut in its redo, and nobody knows how far that was"
	case b != nil && b.Redone:
		why += fmt.Sprintf("; not decided: the start before this one had redone command %d and may have written this", b.Checkpoint+1)
	}
	text := fmt.Sprintf("FINDING round %d %s: %s", e.Round.Number, job.Name, why)
	t := j.of(job.Case)
	if b.fault(synced.against(b)) && !open {
		t.failures = append(t.failures, text)
		return
	}
	j.findings = append(j.findings, text)
	t.findings = append(t.findings, text)
}

// withoutCut names what a round has to say that ended before its cut. It lost
// nothing, but a start without an answer may have been a refusal: a hole.
func (j *judge) withoutCut(e RoundEvidence) {
	why := e.Acks.Ended
	if len(e.Acks.Errors) > 0 {
		why = strings.Join(e.Acks.Errors, "; ")
	}
	j.unfit = append(j.unfit, fmt.Sprintf("round %d was never cut: %s", e.Round.Number, why))
	for _, name := range e.Acks.Open {
		j.holes = append(j.holes, fmt.Sprintf("round %d %s: the round ended while it started, and nobody knows how that went", e.Round.Number, name))
	}
	for _, job := range e.Round.Jobs {
		if m, _ := e.missed(job); m.Torn {
			// Not counted: the start that opens the volume later meets it too.
			j.tailNotes = append(j.tailNotes, fmt.Sprintf("round %d %s, in a round without a cut: %s", e.Round.Number, job.Name, m.Error))
		}
	}
}

// round adds one round that was cut: its losses always, its samples only if it is fit.
// Every volume and stream of it needs a result: its own, or for a left volume
// that of the later round that starts it. One without is a hole.
func (j *judge) round(e RoundEvidence) {
	fit := true
	why := unfit(e)
	if copied := j.sameCut(e); copied != "" {
		j.holes = append(j.holes, fmt.Sprintf("round %d %s", e.Round.Number, copied))
		why = copied
	}
	if why != "" {
		fit = false
		j.unfit = append(j.unfit, fmt.Sprintf("round %d does not count: %s", e.Round.Number, why))
	} else {
		j.valid++
	}
	j.gaps(e)
	for _, job := range e.Round.Jobs {
		if job.starts() && job.Kind != KindDaemon && e.Acks != nil {
			t := j.of(job.Case)
			t.starts++
			if m, ok := e.missed(job); ok && m.Error == "" && m.Why != nothingToRedo && m.Why != noDataToRedo {
				t.passed++
			}
		}
		i := slices.IndexFunc(e.Results, func(r Result) bool { return r.Job == job.Name })
		if i < 0 && job.Left {
			if j.left[leftKey(e, job)] == nil || j.left[leftKey(e, job)].opener <= e.Round.Number {
				j.holes = append(j.holes, fmt.Sprintf("round %d: %s was cut and nobody opened it", e.Round.Number, job.Name))
			}
			continue
		}
		if i < 0 {
			j.holes = append(j.holes, fmt.Sprintf("round %d has no result for %s", e.Round.Number, job.Name))
			continue
		}
		if job.Kind == KindFrames {
			j.addFrames(e, job, e.Results[i], fit)
		} else {
			j.addVolume(e, job, e.Results[i], fit)
		}
	}
}

// sameCut names the round whose cut this one has too ("" if none). A boot ends once, so
// that is copied evidence, which counts once.
func (j *judge) sameCut(e RoundEvidence) string {
	if e.Cut == nil || e.Cut.BootBefore == "" {
		return ""
	}
	if other, ok := j.boots[e.Cut.BootBefore]; ok {
		return "has the cut of " + other + ": copied evidence"
	}
	j.boots[e.Cut.BootBefore] = fmt.Sprintf("round %d of %s", e.Round.Number, e.Round.Run)
	return ""
}

// unfit says why a round tests nothing ("" if it does).
func unfit(e RoundEvidence) string {
	a, c := e.Acks, e.Cut
	switch {
	case a == nil:
		return "no log of the acknowledgements"
	case len(a.Errors) > 0:
		return "the writer reported " + a.Errors[0]
	case !a.CutAsked:
		return "the jobs were not ready before the cut"
	case a.Ended != EndedByCut:
		return a.Ended + " before the cut"
	case c == nil:
		return "no record of the cut"
	case c.PID <= 0 || c.AskedMS <= 0 || c.GoneMS < c.AskedMS:
		return "the record of the cut does not say which process was cut, or when"
	case a.EndedMS != 0 && a.EndedMS < c.AskedMS:
		return "the writer ended before the cut"
	case c.BootBefore == "" || c.BootAfter == "" || c.BootBefore == c.BootAfter:
		return "the boot identity did not change"
	}
	for _, job := range e.Round.Jobs {
		if !job.NoSync {
			continue
		}
		for _, r := range e.Results {
			if r.Job == job.Name && slices.ContainsFunc(r.Streams, func(s Stream) bool { return !s.Missing && s.Whole < a.Count[s.Key] }) {
				return ""
			}
		}
	}
	return "blunt: the control without fsync lost nothing"
}

// logged is what the recorder logged for a key. Its log decides, not the
// number that the verifier was given; without a log the latter is all there is.
// For a volume of the round before, that round's log decides.
func (j *judge) logged(e RoundEvidence, job Job, key string, given int) int {
	switch {
	case job.Resume:
		if l := j.left[leftKey(e, job)]; l != nil && l.acked >= 0 {
			return l.acked
		}
		return job.Logged
	case e.Acks == nil:
		return given
	}
	return e.Acks.Count[key]
}

// keeps: the volume is whole, or its start refused a torn tail and the copy
// without it is whole, and it stands after every one of the want acknowledged
// operations, at most Window later. The rehearsal's kill test asks the same.
func keeps(r Result, want int) bool {
	whole := r.Outcome == OutcomeOK || r.Outcome == OutcomeTorn && r.Tail != nil
	return whole && r.At >= want && r.At <= want+Window
}

func (j *judge) addVolume(e RoundEvidence, job Job, r Result, fit bool) {
	t := j.of(job.Case)
	want := j.logged(e, job, job.Name, r.Logged)
	at := fmt.Sprintf("round %d %s", e.Round.Number, job.Name)
	if !keeps(r, want) {
		text := fmt.Sprintf("%s: outcome %q, state after %d operations, %d acknowledged", at, r.Outcome, r.At, want)
		if r.Logged != want {
			text += fmt.Sprintf(" (the verifier was given %d)", r.Logged)
		}
		if r.Zeros != nil {
			text += fmt.Sprintf(" (zeros from %d to %d, everything acknowledged is in front of them)", r.Zeros.At, r.Zeros.Size)
		}
		t.failures = append(t.failures, text+": "+r.Error)
		return
	}
	if why := e.undoFault(job, r); why != "" {
		t.failures = append(t.failures, at+": "+why)
		return
	}
	j.started(e, job, r)
	// The last left volume was cut while it wrote, not in its start.
	if !fit || job.Left || !e.held(job) || !job.Resume && want < max(1, job.MinAcks) {
		return
	}
	if why, known := e.notInside(job, r); why != "" {
		t.notes = append(t.notes, at+" is no sample: "+why)
		if !known {
			j.holes = append(j.holes, at+": "+why)
		}
		return
	}
	t.samples++
	t.points[job.Point]++
	if job.Kind == KindDaemon {
		t.addDaemon(e, job, r)
	}
	// A start refused for half a frame says nothing about the kept store, and
	// before its REUSE pointer a new store has no name yet.
	if job.Reuse && !job.Restart && r.Outcome == OutcomeOK {
		t.stores++
		if r.Reused {
			t.reused++
		}
	}
}

// addDaemon counts a sample of a daemon.
func (t *tally) addDaemon(e RoundEvidence, job Job, r Result) {
	if job.Point == daemonStarts && e.Acks.Daemon[job.Name] == stateStarts {
		t.inStart++
	}
	if r.Reused && r.Fallback == "" {
		t.wentOn++
	}
	if e.notAsked(r) {
		t.unasked++
	}
}

// notAsked: the evidence does not say how the daemon took its kept store, and its run is one
// that may lack it.
func (e RoundEvidence) notAsked(r Result) bool {
	return !r.Reused && r.Fallback == "" && slices.Contains(neverAsked, e.Round.Run)
}

// daemonSilent adds a finding for a daemon's volume of which nobody knows how it took its kept
// store, whether it is a sample or not. No cut lies between those starts and the look at
// their log, so silence is a fault of the measurement, and never a PASS. It is no rebuild
// that is not explained.
func (j *judge) daemonSilent(e RoundEvidence, job Job, r Result) {
	var why string
	switch {
	case job.Kind != KindDaemon:
	case strings.Contains(r.Unmeasured, silentStart):
		why = r.Unmeasured
	case !r.Reused && r.Fallback == "" && !e.notAsked(r):
		why = "the evidence does not say how the daemon took its kept store"
	}
	if why == "" {
		return
	}
	text := fmt.Sprintf("FINDING round %d %s: %s", e.Round.Number, job.Name, why)
	t := j.of(job.Case)
	t.findings, j.findings = append(t.findings, text), append(j.findings, text)
}

// started notes how the first start after a cut went that lost nothing.
func (j *judge) started(e RoundEvidence, job Job, r Result) {
	t := j.of(job.Case)
	at := fmt.Sprintf("round %d %s", e.Round.Number, job.Name)
	j.volumes++
	m, _ := e.missed(job)
	if r.Outcome == OutcomeTorn {
		j.tails++
		j.tailNotes = append(j.tailNotes, fmt.Sprintf("%s: %s whole up to %d of %d bytes", at, r.Tail.File, r.Tail.At, r.Tail.Size))
	} else if m.Torn {
		// Refused under the recorder, open afterwards: counted once.
		j.tails++
		j.tailNotes = append(j.tailNotes, at+": "+m.Error)
	}
	if r.Unverified > 0 {
		t.notes = append(t.notes, fmt.Sprintf("%s: %d blocks accepted by the redo merge rule", at, r.Unverified))
	}
	j.daemonSilent(e, job, r)
	switch why := r.Fallback; {
	case e.harmless(job, why, r.Block, j.synced(e, job).against(r.Block)):
		if e.old && r.Block == nil {
			j.unexplained++
			why += " (assumed: nobody looked at the block)"
		} else if r.Block != nil {
			why += ": " + r.Block.String()
			t.blocks[r.Block.Found]++
		}
		t.notes = append(t.notes, fmt.Sprintf("%s: rebuilt, not reused: %s", at, why))
	case why != "":
		j.finding(e, job, why, r.Block)
	case job.Reuse && !job.Restart && r.Outcome == OutcomeOK && !r.Reused:
		// Before its REUSE pointer a new store has no name yet; every other
		// job had one when it was cut.
		j.finding(e, job, "the start after the cut did not reuse the store and did not say why", nil)
	}
	if e.Acks != nil && !e.held(job) {
		t.notes = append(t.notes, fmt.Sprintf("%s: never stood at %s: %s%s", at, job.Point, m.Error, m.Why))
	}
}

// held reports whether the job stood at its point when the cut was asked for;
// a job without a point always counts as held.
func (e RoundEvidence) held(job Job) bool {
	if job.Point == "" {
		return true
	}
	if e.Acks == nil {
		return false
	}
	_, ok := e.Acks.Held[job.Name]
	return ok
}

// midRedo reports a start whose point lies behind its redo and that was cut before it
// stood there, without a word: its redo had done any number of frames. One that stood
// there had committed them all, so no version since a checkpoint is left to excuse.
func (e RoundEvidence) midRedo(job Job) bool {
	_, missed := e.missed(job)
	return job.Resume && !e.held(job) && !missed &&
		(job.Point == string(failpoint.RecoverRedoCommitted) || job.Point == string(failpoint.RecoverServing))
}

// missed is what the writer said about a job that ended before its point, if it
// did.
func (e RoundEvidence) missed(job Job) (Miss, bool) {
	if e.Acks == nil {
		return Miss{}, false
	}
	m, ok := e.Acks.Missed[job.Name]
	return m, ok
}

func (j *judge) addFrames(e RoundEvidence, job Job, r Result, fit bool) {
	t := j.of(job.Case)
	if !job.NoSync && !slices.Contains(j.order, job.Name) {
		j.order = append(j.order, job.Name)
	}
	for _, key := range job.Keys() {
		at := fmt.Sprintf("round %d %s", e.Round.Number, key)
		i := slices.IndexFunc(r.Streams, func(s Stream) bool { return s.Key == key })
		if i < 0 {
			j.holes = append(j.holes, at+" has no result")
			continue
		}
		if job.NoSync {
			continue // unfit looks at it
		}
		s := r.Streams[i]
		want := j.logged(e, job, key, s.Logged)
		if s.Whole < want {
			t.failures = append(t.failures, fmt.Sprintf("%s: %d whole frames, %d acknowledged", at, s.Whole, want))
			continue
		}
		if s.Holed() {
			t.notes = append(t.notes, fmt.Sprintf("%s: %d bytes after frame %d that are no beginning of the next", at, s.Rest, s.Whole))
		}
		full := (s.Whole+1)*job.FrameBytes > maxStreamBytes
		if full {
			t.notes = append(t.notes, at+": full before the cut, so no write was cut")
		}
		if !fit || full || want < max(1, job.MinAcks) {
			continue
		}
		t.samples++
		t.points[job.Name]++
		j.frames[job.Name]++
		if s.Torn() {
			j.torn[job.Name]++
			j.tailNotes = append(j.tailNotes, fmt.Sprintf("%s: %d of %d bytes of a frame", at, s.Rest, job.FrameBytes))
		}
	}
}

func (j *judge) verdict(n need) Verdict {
	t := j.of(n.name)
	v := Verdict{Name: n.name, Verdict: Pass, Why: slices.Concat(t.failures, t.findings, t.notes)}
	lack := func(format string, args ...any) {
		v.Verdict = Inconclusive
		v.Why = append(v.Why, fmt.Sprintf(format, args...))
	}
	v.Why = append(v.Why, fmt.Sprintf("%d samples, %d needed", t.samples, n.samples))
	if t.samples < n.samples || len(t.findings) > 0 {
		v.Verdict = Inconclusive
	}
	for _, p := range n.points {
		if t.points[p] < n.each {
			lack("%s: %d samples, %d needed", p, t.points[p], n.each)
		}
	}
	if n.inStart > 0 {
		if t.inStart < n.inStart {
			v.Verdict = Inconclusive
		}
		v.Why = append(v.Why, fmt.Sprintf("%d cuts fell into a start of the daemon, %d needed", t.inStart, n.inStart), t.daemonStores())
	}
	if t.starts > 0 {
		v.Why = append(v.Why, fmt.Sprintf("%d of %d starts rebuilt and were not cut in their start", t.passed, t.starts))
	}
	if len(t.blocks) > 0 {
		v.Why = append(v.Why, fmt.Sprintf("blocks behind the rebuilds: %d at the checkpoint, %d at a version since the checkpoint, %d a mix",
			t.blocks[BlockCheckpointed], t.blocks[BlockSince], t.blocks[BlockMix]))
	}
	// Without Trim a start rebuilds when a block was rewritten after the last
	// checkpoint, which is common; a quarter shows that the kept store was
	// tested as well.
	if t.stores > 0 && 4*t.reused < t.stores {
		lack("only %d of %d kept stores were reused", t.reused, t.stores)
	}
	if len(t.failures) > 0 {
		v.Verdict = Fail
	}
	return v
}

// daemonStores says how many samples of the daemon tested its kept store.
func (t *tally) daemonStores() string {
	text := fmt.Sprintf("%d of %d daemon volumes went on from their kept store", t.wentOn, t.samples)
	if t.unasked > 0 {
		text += fmt.Sprintf(", and for %d nobody asked: the tool of that run did not read the daemon's log", t.unasked)
	}
	return text
}

// tornTails counts for task 9c5; it judges nothing.
func (j *judge) tornTails() Verdict {
	v := Verdict{Name: "torn tails", Verdict: Counted}
	for _, name := range j.order {
		v.Why = append(v.Why, fmt.Sprintf("%s: %d of %d streams end in half a frame", name, j.torn[name], j.frames[name]))
	}
	v.Why = append(v.Why, fmt.Sprintf("volumes: %d of %d starts were refused for half a frame", j.tails, j.volumes))
	v.Why = append(v.Why, j.tailNotes...)
	return v
}
