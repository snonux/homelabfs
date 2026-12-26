package powercut

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/failpoint"
)

// madeUp is evidence of n good rounds, as a run that passes leaves it.
func madeUp(n int, o Options) []RoundEvidence {
	var out []RoundEvidence
	logged := 0
	for i := 1; i <= n; i++ {
		e := RoundEvidence{Round: PlanRound("o55-20270101-r1", "/x", i, logged, o),
			Acks: &Acks{Count: map[string]int{}, Held: map[string]int64{}, CutAsked: true, Ended: EndedByCut},
			Cut:  &Cut{PID: 100 + i, Start: "s", AskedMS: 1000, GoneMS: 2500, BootBefore: fmt.Sprint("boot ", i), BootAfter: fmt.Sprint("boot ", i+1)}}
		for _, j := range e.Round.Jobs {
			if j.Point != "" {
				e.Acks.Held[j.Name] = 40
			}
			if j.Kind == KindDaemon {
				e.Acks.Daemon = map[string]string{j.Name: stateStarts}
			}
			if syncedPoint(j.Point) {
				e.Acks.Synced, e.Acks.SyncedThrough = map[string]int{j.Name: 495}, map[string]uint64{j.Name: 2000}
			}
			if j.Fill {
				e.Acks.Writes = map[string][]WriteFailure{j.Name: {failedAt(5096, 1000)}}
			}
			for _, k := range j.Keys() {
				if !j.Resume {
					e.Acks.Count[k] = goodCount(j)
				}
			}
			if !j.Left {
				e.Results = append(e.Results, goodResult(j))
			}
		}
		logged = 500
		out = append(out, e)
	}
	if n > 0 {
		// No later round opens the last left volume, so the driver does.
		e := &out[n-1]
		i := slices.IndexFunc(e.Round.Jobs, func(j Job) bool { return j.Left })
		e.Results = append(e.Results, goodResult(e.Round.Jobs[i]))
	}
	return out
}

// drop removes the results of the named job in round i.
func drop(e []RoundEvidence, i int, job string) {
	e[i].Results = slices.DeleteFunc(e[i].Results, func(r Result) bool { return r.Job == job })
}

func goodCount(j Job) int {
	if j.Kind == KindFrames {
		return 100
	}
	return 500
}

func goodResult(j Job) Result {
	r := Result{Job: j.Name, Outcome: OutcomeOK, Logged: 500, At: 501, Reused: j.Reuse || j.Kind == KindDaemon}
	if j.Fill {
		r.Journal = &End{"s", 1000, 1000}
	}
	for _, k := range j.Keys() {
		if j.Kind != KindFrames {
			break
		}
		s := Stream{Key: k, Logged: 100, Whole: 100}
		if j.NoSync {
			s.Whole = 30
		}
		r.Streams = append(r.Streams, s)
	}
	return r
}

// result finds a job's result in round i to change it.
func result(e []RoundEvidence, i int, job string) *Result {
	k := slices.IndexFunc(e[i].Results, func(r Result) bool { return r.Job == job })
	return &e[i].Results[k]
}

func verdictOf(t *testing.T, vs []Verdict, name string) Verdict {
	t.Helper()
	for _, v := range vs {
		if v.Name == name {
			return v
		}
	}
	t.Fatalf("no verdict %q in %+v", name, vs)
	return Verdict{}
}

// TestJudgeCuts holds the rules of docs/lab/Power-cut.md section 4: one change
// to good evidence, and the verdict of that case and of the whole.
var judgeCases = []struct {
	name   string
	rounds int
	change func([]RoundEvidence)
	about  string
	want   string
	why    string
}{
	{"good", 12, nil, "all", Pass, ""},
	{"too few rounds", 5, nil, "all", Inconclusive, "round"},
	{"nothing", 0, nil, "all", Inconclusive, "round"},
	{"an acknowledged write is gone", 12, func(e []RoundEvidence) {
		r := result(e, 3, "plain")
		r.Outcome, r.At = OutcomeLost, 480
	}, CaseWrite, Fail, "plain"},
	{"the verifier says ok but its numbers do not", 12, func(e []RoundEvidence) { result(e, 3, "plain").At = 499 }, CaseWrite, Fail, "499"},
	{"more than the script could have run", 12, func(e []RoundEvidence) { result(e, 3, "plain").At = 501 + Window }, CaseWrite, Fail, "plain"},
	{"the verifier read another log", 12, func(e []RoundEvidence) { r := result(e, 3, "plain"); r.Logged, r.At = 400, 401 }, CaseWrite, Fail, "400"},
	{"a state that never was", 12, func(e []RoundEvidence) { result(e, 0, "commit").Outcome = OutcomeWrong }, CaseCheckpoint, Fail, "commit"},
	{"a volume that does not open", 12, func(e []RoundEvidence) { result(e, 1, "start").Outcome = OutcomeRefused }, CaseStart, Fail, "start"},
	{"an unknown outcome", 12, func(e []RoundEvidence) { result(e, 1, "start").Outcome = "" }, CaseStart, Fail, "start"},
	{"a loss counts in a round that counts for nothing else", 12, func(e []RoundEvidence) {
		e[2].Acks.CutAsked = false
		result(e, 2, "rotate").Outcome = OutcomeLost
	}, CaseRotation, Fail, "rotate"},
	{"a synced frame is gone", 12, func(e []RoundEvidence) { result(e, 4, "tear66k").Streams[1].Whole = 99 }, CaseTear, Fail, "tear66k.1"},
	{"streams that were full before the cut", 12, func(e []RoundEvidence) {
		for i := range e {
			for k := range 4 {
				result(e, i, "tear1m").Streams[k].Whole = maxStreamBytes >> 20
			}
		}
	}, CaseTear, Inconclusive, "tear1m"},
	{"bytes nobody wrote", 12, func(e []RoundEvidence) { result(e, 4, "tear4k").Streams[0].Rest = 4096 }, CaseTear, Pass, "tear4k.0"},
	{"the control lost nothing in most rounds", 12, func(e []RoundEvidence) {
		for i := range 6 {
			result(e, i, "control").Streams[0].Whole = 100
		}
	}, "all", Inconclusive, "blunt"},
	{"the guest did not restart", 12, func(e []RoundEvidence) {
		for i := range 6 {
			e[i].Cut.BootAfter = e[i].Cut.BootBefore
		}
	}, "all", Inconclusive, "boot"},
	{"the writer ended before the cut", 12, func(e []RoundEvidence) {
		for i := range 6 {
			e[i].Acks.Ended = "writer ended"
		}
	}, "all", Inconclusive, "writer ended"},
	{"the stream ended just before the cut", 12, func(e []RoundEvidence) {
		for i := range 6 {
			e[i].Acks.EndedMS = 999
		}
	}, "all", Inconclusive, "writer ended"},
	{"the stream ended because of the cut", 12, func(e []RoundEvidence) { e[0].Acks.EndedMS = 1001 }, "all", Pass, "12 of 12"},
	{"zeros at the journal's end are no torn tail", 12, func(e []RoundEvidence) {
		r := result(e, 0, "plain")
		r.Outcome, r.Zeros = OutcomeRefused, &Tail{File: "s", At: 1, Size: 2}
	}, CaseWrite, Fail, "zeros"},
	{"the verifier did not finish", 12, func(e []RoundEvidence) { e[7].Results = nil }, "all", Inconclusive, "round 8"},
	{"a job without a result", 12, func(e []RoundEvidence) { e[7].Results = e[7].Results[1:] }, "all", Inconclusive, "plain"},
	{"nobody opened the last left volume", 12, func(e []RoundEvidence) { drop(e, 11, "left") }, "all", Inconclusive, "round 12: left"},
	{"the last left volume lost a write", 12, func(e []RoundEvidence) { r := result(e, 11, "left"); r.Outcome, r.At = OutcomeLost, 480 }, CaseStart, Fail, "round 12 left"},
	{"the opener of a left volume was told too few", 12, func(e []RoundEvidence) { e[4].Acks.Count["left"] = 600 }, CaseStart, Fail, "600 acknowledged"},
	{"a point never held", 12, func(e []RoundEvidence) {
		for i := 1; i < 12; i += 3 {
			delete(e[i].Acks.Held, "rotate")
		}
	}, CaseRotation, Inconclusive, "segment.before-create"},
	{"the kept store was never reused", 12, func(e []RoundEvidence) {
		for i := range e {
			for k := range e[i].Results {
				e[i].Results[k].Reused, e[i].Results[k].Fallback, e[i].Results[k].Block = false, rewrote, lostWrite()
			}
		}
	}, CaseWrite, Inconclusive, "reused"},
	{"one fallback", 12, func(e []RoundEvidence) {
		r := result(e, 0, "reuse")
		r.Reused, r.Fallback, r.Block = false, rewrote, lostWrite()
	}, CaseWrite, Pass, "command 151"},
	{"a store that was silently not reused", 12, func(e []RoundEvidence) { result(e, 0, "reuse").Reused = false }, CaseWrite, Inconclusive, "did not say why"},
	{"no word whether a job stood at its point", 12, func(e []RoundEvidence) { delete(e[0].Acks.Held, "rotate") }, "all", Inconclusive, "whether rotate stood"},
	{"a job that was still on its way", 12, func(e []RoundEvidence) {
		delete(e[0].Acks.Held, "rotate")
		e[0].Acks.Waiting = []string{"rotate"}
	}, "all", Pass, ""},
	{"no word how far a commit had synced", 12, func(e []RoundEvidence) { e[0].Acks.Synced = nil }, "all", Inconclusive, "had synced its files"},
	{"a key without its count", 12, func(e []RoundEvidence) { delete(e[0].Acks.Count, "tear4k.2") }, "all", Inconclusive, "tear4k.2"},
	{"no record of a cut", 12, func(e []RoundEvidence) { e[0].Cut = nil }, "all", Inconclusive, "cut.json"},
	{"a cut without its time", 12, func(e []RoundEvidence) {
		for i := range 6 {
			e[i].Cut.AskedMS, e[i].Acks.EndedMS = 0, 999
		}
	}, "all", Inconclusive, "or when"},
	{"a cut of no process", 12, func(e []RoundEvidence) {
		for i := range 6 {
			e[i].Cut.PID = 0
		}
	}, "all", Inconclusive, "which process"},
	{"a control without its file", 12, func(e []RoundEvidence) {
		for i := range 6 {
			result(e, i, "control").Streams[0] = Stream{Key: "control.0", Missing: true}
		}
	}, "all", Inconclusive, "blunt"},
	{"a control without a stream", 12, func(e []RoundEvidence) { result(e, 0, "control").Streams = nil }, "all", Inconclusive, "control.0"},
	{"a plan without least counts", 12, func(e []RoundEvidence) {
		for i := range e {
			for k := range e[i].Round.Jobs {
				if e[i].Round.Jobs[k].Name == "plain" {
					e[i].Round.Jobs[k].MinAcks = 0
				}
			}
			e[i].Acks.Count["plain"], result(e, i, "plain").At = 0, 0
		}
	}, CaseWrite, Inconclusive, "12 samples"},
}

func TestJudgeCuts(t *testing.T) {
	for _, tc := range judgeCases {
		t.Run(tc.name, func(t *testing.T) {
			e := madeUp(tc.rounds, Options{})
			if tc.change != nil {
				tc.change(e)
			}
			vs := JudgeCuts(e, Options{})
			v := verdictOf(t, vs, tc.about)
			if v.Verdict != tc.want || !strings.Contains(strings.Join(v.Why, "\n"), tc.why) {
				t.Errorf("%s: %+v, want %s because of %q", tc.about, v, tc.want, tc.why)
			}
			if all := verdictOf(t, vs, "all"); tc.want != Pass && all.Verdict != tc.want {
				t.Errorf("all: %+v, want %s", all, tc.want)
			}
		})
	}
}

// TestJudgeTorn: a torn tail is no loss, but it is named, with its share, so
// that task 9c5 can decide.
func TestJudgeTorn(t *testing.T) {
	e := madeUp(12, Options{})
	r := result(e, 2, "plain")
	r.Outcome, r.Tail = OutcomeTorn, &Tail{File: "s", At: 738, Size: 985}
	s := &result(e, 5, "tear1m").Streams[2]
	s.Rest, s.Prefix = 131072, true
	vs := JudgeCuts(e, Options{})
	if v := verdictOf(t, vs, "all"); v.Verdict != Pass {
		t.Fatalf("%+v", v)
	}
	v := verdictOf(t, vs, "torn tails")
	text := strings.Join(v.Why, "\n")
	for _, want := range []string{"tear1m: 1 of 48", "tear4k: 0 of 48", "volumes: 1 of", "738 of 985"} {
		if !strings.Contains(text, want) {
			t.Errorf("%q is not in:\n%s", want, text)
		}
	}
	// Without the copy that proves the acknowledged writes it is a loss.
	r.At = 480
	if v := verdictOf(t, JudgeCuts(e, Options{}), CaseWrite); v.Verdict != Fail {
		t.Fatalf("a torn volume with a loss: %+v", v)
	}
}

// TestJudgeOptIn: without the option a case is not asked for and says so; with
// it, or with one job of its group in the evidence, it needs its own counts.
func TestJudgeOptIn(t *testing.T) {
	groups := map[string]Options{CaseTrim: {Trim: true}, CasePace: {Trim: true}, CasePointer: {Trim: true}, CaseUndo: {Undo: true}}
	for _, v := range JudgeCuts(madeUp(12, Options{}), Options{}) {
		if _, ok := groups[v.Name]; ok {
			t.Fatalf("a verdict without its option: %+v", v)
		}
	}
	for name, o := range groups {
		good := madeUp(12, o)
		if v := verdictOf(t, JudgeCuts(good, Options{}), name); v.Verdict != Pass {
			t.Errorf("%+v", v)
		}
		if v := verdictOf(t, JudgeCuts(madeUp(12, Options{}), o), name); v.Verdict != Inconclusive {
			t.Errorf("asked for and not run: %+v", v)
		}
		result(good, 4, name).Outcome = OutcomeRefused
		if v := verdictOf(t, JudgeCuts(good, Options{}), "all"); v.Verdict != Fail {
			t.Errorf("%s: %+v", name, v)
		}
	}
	// An older plan with the trim job alone does not pass for the group.
	e := madeUp(12, Options{Trim: true})
	for i := range e {
		e[i].Round.Jobs = slices.DeleteFunc(e[i].Round.Jobs, func(j Job) bool { return j.Case == CasePace })
	}
	if v := verdictOf(t, JudgeCuts(e, Options{}), "all"); v.Verdict != Inconclusive {
		t.Errorf("no pace job: %+v", v)
	}
}

// TestJudgeUndo: without task gc5 the writer undoes nothing. The job then never
// stands at its point, and that is no PASS. Half a frame that the cut left
// before the undo is a torn tail.
func TestJudgeUndo(t *testing.T) {
	e := madeUp(12, Options{Undo: true})
	for i := range e {
		delete(e[i].Acks.Held, "undo")
		e[i].Acks.Missed = map[string]Miss{"undo": {Error: "command 700: no space"}}
	}
	if v := verdictOf(t, JudgeCuts(e, Options{}), CaseUndo); v.Verdict != Inconclusive || !strings.Contains(strings.Join(v.Why, "\n"), "no space") {
		t.Errorf("%+v", v)
	}
	e = madeUp(12, Options{Undo: true})
	r := result(e, 0, "undo")
	r.Outcome, r.Tail = OutcomeTorn, &Tail{File: "s", At: 1, Size: 2}
	if v := verdictOf(t, JudgeCuts(e, Options{}), "all"); v.Verdict != Pass {
		t.Errorf("%+v", v)
	}
	for _, tc := range []struct {
		name, point, all, why string
		change                func(e *RoundEvidence, r *Result)
	}{
		{"between two frames", undoPoints[0], Pass, "between two frames, at 1000", func(e *RoundEvidence, _ *Result) {
			e.Acks.Writes["undo"][0] = failedAt(1000, 1000)
		}},
		{"not measured", undoPoints[0], Inconclusive, "nobody measured where", func(e *RoundEvidence, _ *Result) {
			e.Acks.Writes["undo"][0].FrameAt = nil
		}},
		{"no failure at all", undoPoints[0], Inconclusive, "nobody measured where", func(e *RoundEvidence, _ *Result) { e.Acks.Writes = nil }},
		{"no end after the restart", undoPoints[0], Inconclusive, "after the restart", func(_ *RoundEvidence, r *Result) { r.Journal = nil }},
		{"half a frame after the restart", undoPoints[1], Fail, "600 of 700", func(_ *RoundEvidence, r *Result) { r.Journal = &End{"s", 700, 600} }},
		{"half a frame after a finished undo", undoPoints[2], Fail, "had been synced", func(_ *RoundEvidence, r *Result) {
			r.Outcome, r.Tail = OutcomeTorn, &Tail{File: "s", At: 1, Size: 2}
		}},
	} {
		e := madeUp(12, Options{Undo: true})
		i := slices.Index(undoPoints, tc.point)
		tc.change(&e[i], result(e, i, "undo"))
		vs := JudgeCuts(e, Options{})
		if v := verdictOf(t, vs, CaseUndo); verdictOf(t, vs, "all").Verdict != tc.all || !strings.Contains(strings.Join(v.Why, "\n"), tc.why) ||
			tc.all != Fail && !strings.Contains(strings.Join(v.Why, "\n"), "11 samples") {
			t.Errorf("%s:\n%s", tc.name, said(vs))
		}
	}
}

// TestPlanSupported: a plan with a point that the build does not know is
// refused before any window; the plan without opt-in cases never is.
func TestPlanSupported(t *testing.T) {
	_, ctl := failpoint.NewForTesting()
	_, err := ctl.Enable(reusePointer, failpoint.Rule{Action: failpoint.Block})
	for n := 1; n <= 12; n++ {
		if err := PlanRound("r", "/x", n, 100, Options{Undo: true}).Supported(); err != nil {
			t.Error(err)
		}
		if got := PlanRound("r", "/x", n, 100, Options{Trim: true}).Supported(); (got == nil) != (err == nil) {
			t.Errorf("round %d: %v, the build says %v", n, got, err)
		}
	}
}

// TestEveryCutVolumeIsJudged is the rule of section 4: every volume and every
// stream that was cut is opened and judged, or the run is INCONCLUSIVE at best
// and names it. It takes each result of each round away in turn.
func TestEveryCutVolumeIsJudged(t *testing.T) {
	check := func(e []RoundEvidence, name string) {
		t.Helper()
		v := verdictOf(t, JudgeCuts(e, Options{Trim: true}), "all")
		if v.Verdict != Inconclusive || !strings.Contains(strings.Join(v.Why, "\n"), name) {
			t.Errorf("without %s: %+v", name, v)
		}
	}
	for i, r := range madeUp(12, Options{Trim: true, Undo: true}) {
		for _, job := range r.Round.Jobs {
			if job.Left && i < 11 {
				continue // the next round's start is its result
			}
			e := madeUp(12, Options{Trim: true, Undo: true})
			drop(e, i, job.Name)
			check(e, job.Name)
			for k := range job.Streams {
				if job.NoSync {
					break
				}
				e = madeUp(12, Options{Trim: true, Undo: true})
				s := &result(e, i, job.Name).Streams
				*s = slices.Delete(*s, k, k+1)
				check(e, job.Keys()[k])
			}
		}
	}
	// A round that is missing as a whole takes the opener of a left volume along.
	e := madeUp(12, Options{Trim: true, Undo: true})
	check(slices.Delete(e, 6, 7), "round 6: left")
}
