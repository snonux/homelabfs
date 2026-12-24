package powercut

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Attacks of the second look at rc5-window-prep (REVIEW-rc5-window.md, section 9).

// reviewDaemonRun is evidence of 12 rounds without a fault.
func reviewDaemonRun(t *testing.T) []RoundEvidence {
	t.Helper()
	e := madeUp(12, Options{Trimmed: true, Daemon: true})
	for i := range e {
		x := result(e, i, "first")
		e[i].Acks.Count["first"], x.Logged, x.At = firstAcks, firstAcks, firstAcks
	}
	if v := verdictOf(t, JudgeCuts(e, Options{}), "all"); v.Verdict != Pass {
		t.Fatalf("the evidence without a fault: %+v", v)
	}
	return e
}

// TestReviewADaemonThatDiesInItsFirstTrim (N1): the first trim of the volume comes before
// the job stands at its point. The machine runs then for certain, as no cut was asked for.
func TestReviewADaemonThatDiesInItsFirstTrim(t *testing.T) {
	useStandIn(t)
	line, killed := "", false
	r := reviewDaemonRound(t, shortDir(t), 1)
	reviewWriter(t, r, func(s string) bool {
		if s == fmt.Sprintf("A daemon %d", r.Jobs[0].MinAcks/2) && !killed {
			killed = true
			for _, k := range children(os.Getpid()) {
				_ = syscall.Kill(k, syscall.SIGKILL)
			}
		}
		if line == "" && (s[0] == 'E' || s[0] == 'N') {
			line = s
		}
		return line == ""
	})
	t.Logf("the writer says %q", line)
	// The driver stops at that round. The sheet then has a second window, judged with it.
	first, second := reviewDaemonRun(t)[:4], reviewDaemonRun(t)
	last := madeUp(4, Options{Trimmed: true, Daemon: true})[3]
	for _, x := range last.Results { // the last left volume, which early_left opens
		if x.Job == "left" {
			first[3].Results = append(first[3].Results, x)
		}
	}
	for i := range second {
		second[i].Round = PlanRound("second", "/y", i+1, min(i, 1)*500, Options{Trimmed: true, Daemon: true})
		second[i].Cut.BootBefore, second[i].Cut.BootAfter = fmt.Sprintf("b%d", i), fmt.Sprintf("b%d", i+1)
	}
	stopped := RoundEvidence{Round: PlanRound("rehearsal", "/x", 5, 0, Options{Trimmed: true, Daemon: true}),
		Acks: &Acks{Ended: "an error", Errors: []string{line}}}
	vs := JudgeCuts(append(append(first, stopped), second...), Options{})
	if v := verdictOf(t, vs, "all"); v.Verdict != Fail {
		t.Errorf("the daemon died while the machine ran, and all is %s:\n  %s", v.Verdict, strings.Join(v.Why, "\n  "))
	}
}

// TestReviewNoSampleHidesNoLoss: every reason for "no sample" that this change adds, with a
// volume that is a command short, or wrong, or refused.
func TestReviewNoSampleHidesNoLoss(t *testing.T) {
	for name, x := range map[string]struct {
		round int
		job   string
		miss  Miss
	}{
		"half a frame after a kill": {2, "daemon", Miss{Torn: true, Error: "incomplete journal tail s at 5 of 9"}},
		"nothing to redo":           {5, "start", Miss{Why: nothingToRedo}},
		"no data to redo":           {4, "start", Miss{Why: noDataToRedo}},
	} {
		for outcome, change := range map[string]func(r *Result){
			"short":   func(r *Result) { r.At = r.Logged - 1 },
			"lost":    func(r *Result) { r.Outcome, r.At = OutcomeLost, r.Logged-1 },
			"wrong":   func(r *Result) { r.Outcome, r.At = OutcomeWrong, -1 },
			"refused": func(r *Result) { r.Outcome, r.At = OutcomeRefused, -1 },
			"torn, short": func(r *Result) {
				r.Outcome, r.At, r.Tail = OutcomeTorn, r.Logged-1, &Tail{File: "s", At: 5, Size: 9}
			},
			"zeros": func(r *Result) { r.Outcome, r.At, r.Zeros = OutcomeRefused, -1, &Tail{File: "s", At: 5, Size: 9} },
		} {
			e := reviewDaemonRun(t)
			e[x.round-1].Acks.Missed = map[string]Miss{x.job: x.miss}
			if x.job == "start" {
				delete(e[x.round-1].Acks.Held, "start")
			}
			if v := verdictOf(t, JudgeCuts(e, Options{}), "all"); v.Verdict != Pass {
				t.Fatalf("%s without a loss: %+v", name, v)
			}
			change(result(e, x.round-1, x.job))
			if v := verdictOf(t, JudgeCuts(e, Options{}), "all"); v.Verdict != Fail {
				t.Errorf("%s, %s: %s", name, outcome, v.Verdict)
			}
		}
	}
}

// TestReviewZerosUnderTheRecorderFail: the text that ext4 gave the rehearsal is no torn
// tail, neither for the writer of a volume job nor for that of the daemon.
func TestReviewZerosUnderTheRecorderFail(t *testing.T) {
	err := errors.New("the daemon did not start: at 5405: journal format 2: magic")
	for _, j := range []Job{{Name: "daemon", Kind: KindDaemon}, {Name: "start"}} {
		var b strings.Builder
		(&writer{out: &b}).miss(j, err)
		if !strings.HasPrefix(b.String(), "N ") {
			t.Error(b.String())
		}
	}
}

// TestReviewASecondWindowInSevenRounds: the sheet says that rounds 14 to 20 have each point
// of a trimmed start once.
func TestReviewASecondWindowInSevenRounds(t *testing.T) {
	seen := map[string]int{}
	for n := 14; n <= 20; n++ {
		for _, j := range PlanRound("r", "/x", n, 9, Options{Trimmed: true}).Jobs {
			if j.Case == CaseTrimmedStart && j.Resume {
				seen[j.Point]++
			}
		}
	}
	for _, p := range trimmedStartPoints {
		if seen[p] != 1 {
			t.Errorf("%s: %d times", p, seen[p])
		}
	}
}

// TestReviewLongHold: the recorder may hold a round for 3 minutes. A daemon.starts job takes
// a new reserved port for each start; if they ran out, a sound daemon would get a FAIL.
func TestReviewLongHold(t *testing.T) {
	if os.Getenv("HFS_POWERCUT_LOOP") != "1" {
		t.Skip("set HFS_POWERCUT_LOOP=1 (root: reserved ports and two addresses on lo)")
	}
	realDaemon(t)
	var held time.Time
	starts, over := 0, false
	reviewWriter(t, reviewDaemonRound(t, shortDir(t), 2), func(line string) bool {
		switch {
		case over: // the writer ends its daemon, and says so to a recorder that is gone
		case line[0] == 'E' || line[0] == 'N' || line[0] == 'T':
			t.Errorf("after %d starts, %v: %s", starts, time.Since(held), line)
			return false
		case strings.HasPrefix(line, "P "):
			held = time.Now()
		case line == "D daemon ready":
			starts++
		}
		over = over || !held.IsZero() && time.Since(held) > 60*time.Second
		return !over
	})
	t.Logf("%d starts in %v", starts, time.Since(held))
}

// TestReviewWriterEndsItsDaemon: the recorder is gone, both pipes closed, as when ssh ends.
// Go ends a program that writes to a closed standard output, and then nothing waits for the
// daemon, or kills it.
func TestReviewWriterEndsItsDaemon(t *testing.T) {
	if os.Getenv("HFS_POWERCUT_LOOP") != "1" {
		t.Skip("set HFS_POWERCUT_LOOP=1 (root: reserved ports and two addresses on lo)")
	}
	realDaemon(t)
	bin := t.TempDir()
	tool := filepath.Join(bin, "hfs-powercut")
	if out, err := output("go", "build", "-o", tool, "../../cmd/hfs-powercut"); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if err := os.Symlink(os.Getenv(programEnv), filepath.Join(bin, "homelabfs")); err != nil {
		t.Fatal(err)
	}
	r := reviewDaemonRound(t, shortDir(t), 1)
	if err := Init(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	plan := filepath.Join(bin, "round.json")
	if err := WriteJSON(plan, r); err != nil {
		t.Fatal(err)
	}
	c := exec.Command(tool, "write", "-round", plan)
	in, err := c.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := c.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	lines := bufio.NewScanner(out)
	for n := 1; n <= 20 && lines.Scan(); {
		if lines.Text() == fmt.Sprintf("A daemon %d", n) {
			_, _ = fmt.Fprintf(in, "C daemon %d\n", n)
			n++
		}
	}
	kids := children(c.Process.Pid)
	if len(kids) != 1 {
		t.Fatal(kids)
	}
	_ = out.Close()
	time.Sleep(200 * time.Millisecond) // the daemon's job says one more line
	_ = in.Close()
	err = c.Wait()
	alive := syscall.Kill(kids[0], 0) == nil
	t.Logf("the writer ended with %v; its daemon lives: %v", err, alive)
	if alive {
		t.Error("the daemon outlives the writer: it holds its volume and the address of the next round")
		_ = syscall.Kill(kids[0], syscall.SIGKILL)
	}
}
