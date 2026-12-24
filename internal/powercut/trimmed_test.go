package powercut

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/failpoint"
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
	seen := map[string]int{}
	for n := 1; n <= 12; n++ {
		plain, all := PlanRound("r", "/x", n, n-1, Options{}), PlanRound("r", "/x", n, n-1, Options{Trimmed: true, Daemon: true})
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
		if n > 1 && all.Jobs[5].Seed != PlanRound("r", "/x", n-1, 1, Options{Trimmed: true}).Jobs[4].Seed {
			t.Errorf("round %d starts a volume of another script", n)
		}
	}
	for c, points := range map[string][]string{CaseTrimmedStart: trimmedStartPoints, CaseFirstTrim: firstTrimPoints, CaseDaemon: daemonPoints} {
		for _, p := range points {
			want := 1
			if p == string(failpoint.StoragePayloadWritten) {
				want = 3
			}
			if seen[c+" "+p] < want {
				t.Errorf("12 rounds have %s at %s %d times", c, p, seen[c+" "+p])
			}
		}
	}
	// The admin socket of the daemon has this name in its control directory; FreeBSD
	// takes 103 bytes.
	dir := PlanRound("r", "/pc-power-cut-20261231-r99", 99, 0, Options{Daemon: true}).Jobs[5].Dir
	if n := len(dir + "/control/admin-" + strings.Repeat("x", 36) + ".sock"); n > 103 || !strings.HasSuffix(dir, "-daemon") {
		t.Errorf("%s: a socket name of %d bytes", dir, n)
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
		for i, r := range e.Results {
			if r.Zeros != nil { // ext4, see TestLoopCut
				e.Results[i].Outcome, e.Results[i].Tail = OutcomeTorn, r.Zeros
			}
		}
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
