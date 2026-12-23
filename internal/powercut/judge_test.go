package powercut

import (
	"slices"
	"strings"
	"testing"
)

// madeUp is evidence of n good rounds, as a run that passes leaves it.
func madeUp(n int, trim bool) []RoundEvidence {
	var out []RoundEvidence
	logged := 0
	for i := 1; i <= n; i++ {
		e := RoundEvidence{Round: PlanRound("o55-20270101-r1", "/x", i, logged, trim),
			Acks: &Acks{Count: map[string]int{}, Held: map[string]int64{}, CutAsked: true, Ended: EndedByCut},
			Cut:  &Cut{PID: 100 + i, Start: "s", AskedMS: 1000, GoneMS: 2500, BootBefore: "a", BootAfter: "b"}}
		for _, j := range e.Round.Jobs {
			if j.Point != "" {
				e.Acks.Held[j.Name] = 40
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
	r := Result{Job: j.Name, Outcome: OutcomeOK, Logged: 500, At: 501, Reused: j.Reuse}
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
func TestJudgeCuts(t *testing.T) {
	for _, tc := range []struct {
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
					result(e, i, "tear1m").Streams[k].Whole = 128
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
					e[i].Results[k].Reused, e[i].Results[k].Fallback = false, "no index.db"
				}
			}
		}, CaseWrite, Inconclusive, "reused"},
		{"one fallback", 12, func(e []RoundEvidence) { r := result(e, 0, "reuse"); r.Reused, r.Fallback = false, "redo" }, CaseWrite, Pass, "redo"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := madeUp(tc.rounds, false)
			if tc.change != nil {
				tc.change(e)
			}
			vs := JudgeCuts(e, false)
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
	e := madeUp(12, false)
	r := result(e, 2, "plain")
	r.Outcome, r.Tail = OutcomeTorn, &Tail{File: "s", At: 738, Size: 985}
	s := &result(e, 5, "tear1m").Streams[2]
	s.Rest, s.Prefix = 131072, true
	vs := JudgeCuts(e, false)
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
	if v := verdictOf(t, JudgeCuts(e, false), CaseWrite); v.Verdict != Fail {
		t.Fatalf("a torn volume with a loss: %+v", v)
	}
}

// TestJudgeTrimIsOptIn: without the option the case is not asked for and says
// so; with it, it needs its own counts.
func TestJudgeTrimIsOptIn(t *testing.T) {
	for _, v := range JudgeCuts(madeUp(12, false), false) {
		if v.Name == CaseTrim {
			t.Fatalf("a trim verdict without trim: %+v", v)
		}
	}
	if v := verdictOf(t, JudgeCuts(madeUp(12, true), true), CaseTrim); v.Verdict != Pass {
		t.Fatalf("%+v", v)
	}
	if v := verdictOf(t, JudgeCuts(madeUp(12, false), true), CaseTrim); v.Verdict != Inconclusive {
		t.Fatalf("asked for and not run: %+v", v)
	}
	e := madeUp(12, true)
	result(e, 4, "trim").Outcome = OutcomeRefused
	if v := verdictOf(t, JudgeCuts(e, true), "all"); v.Verdict != Fail {
		t.Fatalf("%+v", v)
	}
}

// TestEveryCutVolumeIsJudged is the rule of section 4: every volume and every
// stream that was cut is opened and judged, or the run is INCONCLUSIVE at best
// and names it. It takes each result of each round away in turn.
func TestEveryCutVolumeIsJudged(t *testing.T) {
	check := func(e []RoundEvidence, name string) {
		t.Helper()
		v := verdictOf(t, JudgeCuts(e, true), "all")
		if v.Verdict != Inconclusive || !strings.Contains(strings.Join(v.Why, "\n"), name) {
			t.Errorf("without %s: %+v", name, v)
		}
	}
	for i, r := range madeUp(12, true) {
		for _, job := range r.Round.Jobs {
			if job.Left && i < 11 {
				continue // the next round's start is its result
			}
			e := madeUp(12, true)
			drop(e, i, job.Name)
			check(e, job.Name)
			for k := range job.Streams {
				if job.NoSync {
					break
				}
				e = madeUp(12, true)
				s := &result(e, i, job.Name).Streams
				*s = slices.Delete(*s, k, k+1)
				check(e, job.Keys()[k])
			}
		}
	}
	// A round that is missing as a whole takes the opener of a left volume along.
	e := madeUp(12, true)
	check(slices.Delete(e, 6, 7), "round 6: left")
}
