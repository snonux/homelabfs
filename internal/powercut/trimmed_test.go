package powercut

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/fsservice"
)

// The cases of docs/lab/Power-cut-trim-window.md without the daemon.

// trimmedCases are what a rehearsal of them needs.
var trimmedCases = []string{CaseTrimmedStart, CaseFirstTrim, CaseControl}

// TestKillInTrimmedStarts kills a chain of rounds. Every start opens a trimmed volume,
// and every first trim stands at its point, with a second segment to unlink behind it.
func TestKillInTrimmedStarts(t *testing.T) {
	last := 8
	if testing.Short() {
		last = 3
	}
	root, logged, held := t.TempDir(), 0, 0
	for n := 1; n <= last; n++ {
		r := only(PlanRound("rehearsal", root, n, logged, Options{Trimmed: true}), trimmedCases...)
		if err := r.Supported(); err != nil {
			t.Fatal(err)
		}
		e := rehearse(t, r, nil, cutAll)
		logged = e.Acks.Count["left"]
		if len(e.Acks.Errors) > 0 || e.Acks.Ended != EndedByCut {
			t.Fatalf("round %d: %+v", n, e.Acks)
		}
		for _, j := range r.Jobs {
			m := e.Acks.Missed[j.Name]
			switch {
			case j.Point == "" || e.held(j):
			case j.Case != CaseTrimmedStart || !harmless(j, m.Why, m.Block, 0):
				t.Errorf("round %d: %s never stood at %s: %+v", n, j.Name, j.Point, m)
			}
			if j.Resume && e.held(j) {
				held++
			}
		}
		if n == last {
			openLast(t, &e)
		}
		for _, x := range e.Results {
			if x.Outcome != OutcomeOK || x.Fallback != "" || x.Unmeasured != "" {
				t.Errorf("round %d: %+v", n, x)
			}
		}
	}
	if held < (last-1)/2 {
		t.Errorf("%d of %d starts stood at their point", held, last-1)
	}
}

// TestAnUntrimmedLeftVolumeIsNoTrimmedStart: the start job looks before it opens it.
func TestAnUntrimmedLeftVolumeIsNoTrimmedStart(t *testing.T) {
	root := t.TempDir()
	r := only(PlanRound("rehearsal", root, 1, 0, Options{Trimmed: true}), CaseTrimmedStart)
	if err := Init(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	j := only(PlanRound("rehearsal", root, 2, 10, Options{Trimmed: true}), CaseTrimmedStart).Jobs[1]
	w := &writer{armed: make(chan struct{})}
	close(w.armed)
	if err := w.start(t.Context(), j); err == nil || !strings.Contains(err.Error(), "begins at frame 1") {
		t.Errorf("%v", err)
	}
}

// TestTrimmedPlan: the new cases are opt-in, take the place of the plain start only, and
// leave every other job as it was.
func TestTrimmedPlan(t *testing.T) {
	for _, first := range []int{1, 13} { // the window, and the one after an INCONCLUSIVE
		seen := map[string]int{}
		for n := first; n < first+12; n++ {
			trimmedRound(t, n, n-first, seen)
		}
		chances(t, first, seen)
	}
	// The admin socket of the daemon has this name in its control directory; FreeBSD
	// takes 103 bytes.
	dir := PlanRound("r", "/pc-power-cut-20261231-r99", 99, 0, Options{Daemon: true}).Jobs[5].Dir
	if n := len(dir + "/control/admin-" + strings.Repeat("x", 36) + ".sock"); n > 103 || !strings.HasSuffix(dir, "-daemon") {
		t.Errorf("%s: a socket name of %d bytes", dir, n)
	}
}

// trimmedRound looks at round n of a window and counts its points in seen.
func trimmedRound(t *testing.T, n, logged int, seen map[string]int) {
	t.Helper()
	plain, all := PlanRound("r", "/x", n, logged, Options{}), PlanRound("r", "/x", n, logged, Options{Trimmed: true, Daemon: true})
	if err := all.Validate(); err != nil {
		t.Fatal(err)
	}
	for i, j := range plain.Jobs[:5] {
		if got := all.Jobs[i]; j.Name != "left" && got != j || got.Seed != j.Seed || got.Dir != j.Dir {
			t.Errorf("round %d: %+v became %+v", n, j, got)
		}
	}
	for _, j := range all.Jobs {
		seen[j.Case+" "+j.Point]++
		if j.Case == CaseStart || j.Case == CaseTrimmedStart && !j.Trim {
			t.Errorf("round %d: %+v", n, j)
		}
	}
	if logged > 0 && all.Jobs[5].Seed != PlanRound("r", "/x", n-1, 1, Options{Trimmed: true}).Jobs[4].Seed {
		t.Errorf("round %d starts a volume of another script", n)
	}
}

// chances: how often the 12 rounds from first on come to each point. A start can pass
// some of them without a fault.
// trimWindow is the evidence of rounds first to last in a run of their own, without a fault.
func trimWindow(run string, first, last int) []RoundEvidence {
	o := Options{Trimmed: true, Daemon: true}
	e := madeUp(last, o)[first-1:]
	for i := range e {
		n := first + i
		e[i].Round = PlanRound(run, "/"+run, n, min(i, 1)*500, o)
		e[i].Cut.BootBefore, e[i].Cut.BootAfter = fmt.Sprint(run, n), fmt.Sprint(run, n+1)
		x := result(e, i, "first")
		e[i].Acks.Count["first"], x.Logged, x.At = firstAcks, firstAcks, firstAcks
	}
	if first > 1 { // the first round of a run has no volume to start
		delete(e[0].Acks.Held, "start")
		e[0].Results = slices.DeleteFunc(e[0].Results, func(r Result) bool { return r.Job == "start" })
	}
	return e
}

// TestWindowsForTheRoomOnF3: which windows can pass at all, as the run sheet says (section 5):
// 8 rounds hold only 7 starts of a trimmed volume, one less than the judge wants.
func TestWindowsForTheRoomOnF3(t *testing.T) {
	for name, x := range map[string]struct {
		e    []RoundEvidence
		want string
	}{
		"8 rounds":               {trimWindow("a", 1, 8), Inconclusive},
		"10 rounds":              {trimWindow("a", 1, 10), Pass},
		"12 rounds":              {trimWindow("a", 1, 12), Pass},
		"8 and 8 more":           {append(trimWindow("a", 1, 8), trimWindow("b", 9, 16)...), Pass},
		"12 and a second with 8": {append(trimWindow("a", 1, 12), trimWindow("b", 13, 20)...), Pass},
	} {
		vs := JudgeCuts(x.e, Options{})
		if v := verdictOf(t, vs, "all"); v.Verdict != x.want {
			t.Errorf("%s: %+v", name, v)
		}
		if v := verdictOf(t, vs, CaseTrimmedStart); v.Verdict != x.want {
			t.Errorf("%s: %+v", name, v)
		}
	}
}

func chances(t *testing.T, first int, seen map[string]int) {
	t.Helper()
	least := map[string]int{string(failpoint.StoragePayloadWritten): 3, string(failpoint.RecoverRedoWrite): 2, string(failpoint.RecoverL0Committed): 2}
	for c, points := range map[string][]string{CaseTrimmedStart: trimmedStartPoints, CaseFirstTrim: firstTrimPoints, CaseDaemon: daemonPoints} {
		for _, p := range points {
			if got := seen[c+" "+p]; got < max(1, least[p]) {
				t.Errorf("the 12 rounds from %d on have %s at %s %d times", first, c, p, got)
			}
		}
	}
}

// TestTrimmedNeeds: which cases a window has to show, and what is no sample.
func TestTrimmedNeeds(t *testing.T) {
	names := func(o Options, rounds ...RoundEvidence) (out []string) {
		for _, n := range needs(o, rounds) {
			out = append(out, n.name)
		}
		return out
	}
	round := func(o Options) RoundEvidence { return RoundEvidence{Round: PlanRound("r", "/x", 2, 9, o)} }
	base := []string{CaseWrite, CaseCheckpoint, CaseRotation, CaseStart, CaseTear}
	if got := names(Options{}, round(Options{})); !slices.Equal(got, base) {
		t.Errorf("a plain window asks for %v", got)
	}
	want := []string{CaseWrite, CaseCheckpoint, CaseRotation, CaseTear, CaseTrimmedStart, CaseFirstTrim, CaseDaemon}
	if got := names(Options{}, round(Options{Trimmed: true, Daemon: true})); !slices.Equal(got, want) {
		t.Errorf("the evidence alone asks for %v", got)
	}
	if got := names(Options{Trimmed: true}, round(Options{}), round(Options{Trimmed: true})); !slices.Contains(got, CaseStart) || !slices.Contains(got, CaseTrimmedStart) {
		t.Errorf("both kinds of windows ask for %v", got)
	}
	e := RoundEvidence{Acks: &Acks{}}
	for i, p := range firstTrimPoints {
		why, known := e.notInside(Job{Case: CaseFirstTrim, Point: p}, Result{Unmeasured: onlyOneUnlink})
		if (why == "") != (i == 0) || !known {
			t.Errorf("%s: %q, %v", p, why, known)
		}
	}
	for _, x := range []struct {
		first   uint64
		removed int
		want    bool
	}{{40, 0, false}, {40, 1, true}, {1, 1, false}, {1, 2, true}} {
		if severalUnlinks(x.first, x.removed) != x.want {
			t.Errorf("%+v", x)
		}
	}
	payload, redo := string(failpoint.StoragePayloadWritten), string(failpoint.RecoverRedoWrite)
	for _, x := range []struct {
		j    Job
		want bool
	}{{Job{Case: CaseTrimmedStart, Point: payload}, true}, {Job{Case: CaseTrimmedStart, Point: redo}, false}, {Job{Case: CaseTrim, Point: payload}, false}} {
		if harmless(x.j, noDataToRedo, nil, 0) != x.want {
			t.Errorf("%+v", x.j)
		}
	}
}

// TestAStartThatSkippedL0IsAFinding: only a start without a frame to redo may pass the
// commit of L0. One that redid frames and did not come there is a fault.
func TestAStartThatSkippedL0IsAFinding(t *testing.T) {
	l0, reused := string(failpoint.RecoverL0Committed), fsservice.ReuseStatus{Reused: true}
	for _, x := range []struct {
		j      Job
		redone uint64
		want   bool
	}{
		{Job{Case: CaseTrimmedStart, Point: l0}, 0, true},
		{Job{Case: CaseTrimmedStart, Point: l0}, 1, false},
		{Job{Case: CaseTrimmedStart, Point: string(failpoint.RecoverServing)}, 0, false},
		{Job{Case: CaseStart, Point: l0}, 0, false},
	} {
		why := passed(x.j, reused, x.redone)
		if harmless(x.j, why, nil, 0) != x.want {
			t.Errorf("%+v with %d frames: %q", x.j, x.redone, why)
		}
	}
	e := madeUp(12, Options{Trimmed: true})
	for i := range e {
		x := result(e, i, "first")
		e[i].Acks.Count["first"], x.Logged, x.At = firstAcks, firstAcks, firstAcks
	}
	for _, x := range []struct {
		rounds []int // that had nothing to redo, of the two at this point
		want   string
	}{{[]int{5}, Pass}, {[]int{5, 10}, Inconclusive}} {
		for _, n := range x.rounds {
			delete(e[n-1].Acks.Held, "start")
			e[n-1].Acks.Missed = map[string]Miss{"start": {Why: nothingToRedo}}
		}
		vs := JudgeCuts(e, Options{})
		if v := verdictOf(t, vs, "all"); v.Verdict != x.want || strings.Contains(said(vs), "FINDING") {
			t.Errorf("rounds %v: %s", x.rounds, said(vs))
		}
	}
}

// TestZerosAreExcusedInARehearsalOnly: a trimmed start that met zeros under the recorder
// is a FAIL for the judge, and a torn tail for the rehearsal on ext4.
func TestZerosAreExcusedInARehearsalOnly(t *testing.T) {
	e := madeUp(12, Options{Trimmed: true})
	for i := range e {
		x := result(e, i, "first")
		e[i].Acks.Count["first"], x.Logged, x.At = firstAcks, firstAcks, firstAcks
	}
	delete(e[4].Acks.Held, "start")
	e[4].Acks.Missed = map[string]Miss{"start": {Error: "at 5405: journal format 2: magic"}}
	x := result(e, 4, "start")
	x.Outcome, x.Zeros = OutcomeRefused, &Tail{File: "s", At: 5405, Size: 6415}
	if v := verdictOf(t, JudgeCuts(e, Options{}), CaseTrimmedStart); v.Verdict != Fail {
		t.Errorf("%+v", v)
	}
	excuseZeros(t, e[4])
	if v := verdictOf(t, JudgeCuts(e, Options{}), CaseTrimmedStart); v.Verdict != Pass {
		t.Errorf("%+v", v)
	}
}

// TestLoopCutTrimmed is TestLoopCut for the cases of this file and for the real daemon,
// which it builds.
func TestLoopCutTrimmed(t *testing.T) {
	if os.Getenv("HFS_POWERCUT_LOOP") != "1" {
		t.Skip("set HFS_POWERCUT_LOOP=1 (root, loop devices, 4 GiB in /dev/shm)")
	}
	realDaemon(t)
	l := newLoop(t)
	o := Options{Trimmed: true, Daemon: true}
	var all []RoundEvidence
	for n, logged := 1, 0; n <= 12; n++ { // as in the run sheet
		e := rehearse(t, PlanRound("rehearsal", l.root, n, logged, o), nil, l.cut)
		logged = e.Acks.Count["left"]
		if n == 12 {
			openLast(t, &e)
		}
		excuseZeros(t, e)
		all = append(all, e)
		l.tidy(e.Round)
	}
	for _, v := range JudgeCuts(all, o) {
		t.Logf("%s: %s\n  %s", v.Name, v.Verdict, strings.Join(v.Why, "\n  "))
		if v.Verdict != Pass && v.Verdict != Counted {
			t.Errorf("%s is %s", v.Name, v.Verdict)
		}
	}
}

// realDaemon builds homelabfs and gives lo the two addresses, as the guest script does.
func realDaemon(t *testing.T) {
	t.Helper()
	program := t.TempDir() + "/homelabfs"
	if out, err := output("go", "build", "-o", program, "../../cmd/homelabfs"); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	t.Setenv(programEnv, program)
	env, err := daemonHere()
	if err != nil {
		t.Fatal(err)
	}
	listen, _, _ := strings.Cut(env.listen, ":")
	for i, a := range []string{listen, env.client} {
		if err := addLoopback(fmt.Sprintf("lo:%d", i+1), a); err != nil {
			t.Fatal(err)
		}
	}
}
