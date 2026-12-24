package powercut

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// What two starts say that rebuilt: a block was rewritten after the checkpoint,
// and one of many reasons that no cut may cause.
const (
	rewrote = "storage: kept store not reused: redo source sequence 733: IO: payload block checksum mismatch: block 1"
	damaged = "storage: kept store not reused: index pass: damaged"
)

// lostWrite is a block whose last write a cut took.
func lostWrite() *BlockReport {
	return &BlockReport{Sequence: 733, Block: 1, File: "f000003", Command: 150, Checkpoint: 140, Found: BlockSince, Parts: []int{151}}
}

// blockLine is the line with which the writer reports lostWrite.
func blockLine() string {
	raw, _ := json.Marshal(lostWrite())
	return "K start " + string(raw) + "\n"
}

// said is a list of verdicts as text.
func said(vs []Verdict) string {
	var b strings.Builder
	for _, v := range vs {
		b.WriteString(v.Verdict + " " + v.Name + ": " + strings.Join(v.Why, "\n  ") + "\n")
	}
	return b.String()
}

// planned writes the driver's list of checksums, as `plan` makes it.
func planned(t *testing.T, dir, guestSum string) {
	t.Helper()
	text := strings.Repeat("1", 64) + "  tools/lab/power-cut-window.sh\n" +
		strings.Repeat("2", 64) + "  ~/hfs-x/hfs-powercut\n" +
		guestSum + "  ~/hfs-x/hfs-powercut.freebsd\n"
	if err := os.WriteFile(filepath.Join(dir, "plan.sha256sums"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// uncutRound records a round 13 that ends before its cut: its jobs get their
// acknowledgements and hold (armed), then the writer says lines at once.
func uncutRound(t *testing.T, armed bool, lines string) RoundEvidence {
	t.Helper()
	r := PlanRound("o55-20270101-r1", "/x", 13, 500, Options{})
	p := startPeer(t, r)
	goes := make(chan struct{})
	go func() {
		for p.in.Scan() {
			if p.in.Text() == "G" {
				close(goes)
			}
		}
	}()
	for _, j := range r.Jobs {
		for _, k := range j.Keys() {
			for n := 1; armed && !j.Resume && n <= j.MinAcks; n++ {
				p.say("A %s %d", k, n)
			}
		}
	}
	if armed {
		<-goes
	}
	p.say("%s", lines)
	a := <-p.done
	if a.CutAsked {
		t.Fatalf("the round was cut: %+v", a)
	}
	return RoundEvidence{Round: r, Acks: a}
}

// TestARefusedStartWithoutACut is R1 of review round 2: a round that never came
// to its cut still started the volume that the round before had cut.
func TestARefusedStartWithoutACut(t *testing.T) {
	const broken = "E reuse command 80: input/output error"
	for _, tc := range []struct {
		name, lines string
		armed       bool
		all, why    string
	}{
		{"refused, then another job fails", "N start index.db: checksum mismatch\n" + broken, true, Fail, "index.db: checksum mismatch"},
		{"half a frame", "T start torn tail in s at 738 of 985\n" + broken, true, Pass, "738 of 985"},
		{"the start went through", blockLine() + "B start " + rewrote + "\n" + broken, true, Pass, "command 80: input/output error"},
		{"nobody looked at the block", "B start " + rewrote + "\n" + broken, true, Inconclusive, "nobody looked"},
		{"the start rebuilt for another reason", "B start " + damaged + "\n" + broken, true, Inconclusive, "round 13 start: " + damaged},
		{"the start had not begun", broken, false, Pass, "command 80: input/output error"},
		{"the start was under way", broken, true, Inconclusive, "round 13 start"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vs, err := JudgeAll([]string{writeEvidence(t, append(madeUp(12, Options{}), uncutRound(t, tc.armed, tc.lines)))}, Options{})
			if err != nil {
				t.Fatal(err)
			}
			if got := vs[len(vs)-1].Verdict; got != tc.all || !strings.Contains(said(vs), tc.why) {
				t.Errorf("%s, want %s because of %q:\n%s", got, tc.all, tc.why, said(vs))
			}
		})
	}
	// The refusal comes behind the other job's error: never a PASS.
	e := append(madeUp(12, Options{}), uncutRound(t, true, broken+"\nN start index.db: checksum mismatch"))
	if vs, err := JudgeAll([]string{writeEvidence(t, e)}, Options{}); err != nil || vs[len(vs)-1].Verdict == Pass {
		t.Errorf("%v\n%s", err, said(vs))
	}
}

// TestAnUncutRoundOpensNothing: its start job is no result for the volume that
// the round before left.
func TestAnUncutRoundOpensNothing(t *testing.T) {
	e := madeUp(12, Options{})
	drop(e, 11, "left")
	vs, err := JudgeAll([]string{writeEvidence(t, append(e, uncutRound(t, true, "B start "+rewrote+"\nE reuse x")))}, Options{})
	if err != nil || vs[len(vs)-1].Verdict != Inconclusive || !strings.Contains(said(vs), "round 12: left was cut and nobody opened it") {
		t.Errorf("%v\n%s", err, said(vs))
	}
}

// TestJudgeAllOneBuild is R2 of review round 2: rounds of two builds are no
// evidence for either. The verdict names what it read.
func TestJudgeAllOneBuild(t *testing.T) {
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	e := madeUp(12, Options{})
	first, second := writeEvidence(t, e[:6]), writeEvidence(t, e[6:])
	for _, tc := range []struct{ one, two, want, why string }{
		{a, a, Pass, a[:12]},
		{a, b, Inconclusive, b[:12]},
	} {
		planned(t, first, tc.one)
		planned(t, second, tc.two)
		vs, err := JudgeAll([]string{first, second}, Options{})
		if err != nil {
			t.Fatal(err)
		}
		if got := vs[len(vs)-1].Verdict; got != tc.want || !strings.Contains(said(vs), tc.why) || !strings.Contains(said(vs), "rounds 7 to 12") {
			t.Errorf("%s and %s: %s\n%s", tc.one[:2], tc.two[:2], got, said(vs))
		}
	}
	// A loss stays a FAIL, whatever the builds.
	result(e, 3, "plain").Outcome = OutcomeLost
	lost := writeEvidence(t, e[:6])
	planned(t, lost, a)
	if vs, err := JudgeAll([]string{lost, second}, Options{}); err != nil || vs[len(vs)-1].Verdict != Fail {
		t.Errorf("%v\n%s", err, said(vs))
	}
	if err := os.Remove(filepath.Join(second, "plan.sha256sums")); err != nil {
		t.Fatal(err)
	}
	if vs, err := JudgeAll([]string{first, second}, Options{}); err != nil || vs[len(vs)-1].Verdict != Inconclusive {
		t.Errorf("a run without a list of its files: %v\n%s", err, said(vs))
	}
	// The same rounds twice would be twice the samples.
	if vs, err := JudgeAll([]string{first, first}, Options{}); err == nil {
		t.Errorf("one run counted twice:\n%s", said(vs))
	}
}

// TestJudgeAllARoundWithoutPlan: the guest did not start, so the round's folder
// is empty. The other rounds are still judged; the folder is named.
func TestJudgeAllARoundWithoutPlan(t *testing.T) {
	dir := writeEvidence(t, madeUp(12, Options{}))
	if err := os.Mkdir(filepath.Join(dir, "cut-13"), 0o700); err != nil {
		t.Fatal(err)
	}
	if vs, err := JudgeAll([]string{dir}, Options{}); err != nil || vs[len(vs)-1].Verdict != Pass || !strings.Contains(said(vs), "cut-13") {
		t.Errorf("%v\n%s", err, said(vs))
	}
	// With anything else in it the plan is lost, not missing.
	if err := os.WriteFile(filepath.Join(dir, "cut-13", "acks.log"), []byte("1 A plain 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if vs, err := JudgeAll([]string{dir}, Options{}); err != nil || vs[len(vs)-1].Verdict != Inconclusive || !strings.Contains(said(vs), "cut-13 has no readable plan") {
		t.Errorf("a round without its plan: %v\n%s", err, said(vs))
	}
}

// TestJudgeNamesStartsThatWereNotCut: a start that rebuilds passes no point, so
// no round cuts it in its start. The verdict says how many that were.
func TestJudgeNamesStartsThatWereNotCut(t *testing.T) {
	e := madeUp(12, Options{})
	for _, i := range []int{1, 2} {
		delete(e[i].Acks.Held, "start")
		e[i].Acks.Missed = map[string]Miss{"start": {Why: rewrote, Block: lostWrite()}}
	}
	v := verdictOf(t, JudgeCuts(e, Options{}), CaseStart)
	if v.Verdict != Pass || !strings.Contains(strings.Join(v.Why, "\n"), "2 of 11 starts") {
		t.Errorf("%+v", v)
	}
}

// TestOnlyOneReasonToRebuildIsHarmless is T2 of review round 3: a damaged index
// must not hide behind "rebuilt", neither in the start under the recorder nor in
// the first start after a cut. It is no loss, so no FAIL, but never a PASS, and
// the last verdict names it.
func TestOnlyOneReasonToRebuildIsHarmless(t *testing.T) {
	const empty = "reused: no frame after the checkpoint"
	for _, tc := range []struct{ why, point, want string }{
		{rewrote, "", Pass},
		{damaged, "", Inconclusive},
		{"", "", Inconclusive}, // a writer that does not say why
		{strings.Replace(rewrote, "redo source", "index pass: redo source", 1), "", Inconclusive},
		{rewrote + "; and more", "", Inconclusive},
		{empty, startPoints[1], Pass},
		{empty, startPoints[3], Inconclusive},
	} {
		e := madeUp(12, Options{})
		job := &e[5].Round.Jobs[5] // the start of round 6
		if tc.point != "" {
			job.Point = tc.point
		}
		delete(e[5].Acks.Held, "start")
		e[5].Acks.Missed = map[string]Miss{"start": {Why: tc.why, Block: lostWrite()}}
		vs := JudgeCuts(e, Options{})
		if start, all := verdictOf(t, vs, CaseStart), verdictOf(t, vs, "all"); start.Verdict != tc.want || all.Verdict != tc.want ||
			(tc.want != Pass) != strings.Contains(strings.Join(all.Why, "\n"), "FINDING round 6 start") {
			t.Errorf("under the recorder, %q at %s:\n%s", tc.why, job.Point, said(vs))
		}
		if tc.why == "" || tc.point != "" {
			continue
		}
		e = madeUp(12, Options{})
		r := result(e, 5, "reuse")
		r.Reused, r.Fallback, r.Block = false, tc.why, lostWrite()
		vs = JudgeCuts(e, Options{})
		if write, all := verdictOf(t, vs, CaseWrite), verdictOf(t, vs, "all"); write.Verdict != tc.want || all.Verdict != tc.want ||
			(tc.want != Pass) != strings.Contains(strings.Join(all.Why, "\n"), "FINDING round 6 reuse") {
			t.Errorf("after the cut, %q:\n%s", tc.why, said(vs))
		}
	}
}

// TestAMissingFirstRound is T3 of review round 3: the second round starts the
// volume that the first left, so the judge can see that the first is not there,
// or that its folder was emptied, or its log lost.
func TestAMissingFirstRound(t *testing.T) {
	for _, tc := range []struct {
		name, why string
		change    func(first string) error
	}{
		{"missing", "round 2 start", os.RemoveAll},
		{"emptied", "round 2 start", func(first string) error {
			if err := os.RemoveAll(first); err != nil {
				return err
			}
			return os.Mkdir(first, 0o700)
		}},
		{"without its log", "round 1 has no acks.json", func(first string) error { return os.Remove(filepath.Join(first, "acks.json")) }},
	} {
		dir := writeEvidence(t, madeUp(12, Options{}))
		if err := tc.change(filepath.Join(dir, "cut-01")); err != nil {
			t.Fatal(err)
		}
		if vs, err := JudgeAll([]string{dir}, Options{}); err != nil || vs[len(vs)-1].Verdict != Inconclusive || !strings.Contains(said(vs), tc.why) {
			t.Errorf("%s: %v\n%s", tc.name, err, said(vs))
		}
	}
}
