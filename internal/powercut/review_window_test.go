package powercut

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/nfsfront/nfsdev"
)

// Attacks of the independent review of rc5-window-prep (REVIEW-rc5-window.md). The names
// of the findings are those of the report. A test that holds what the review asks for, and
// that the reviewed commit does not do, fails there; the report lists which.

// reviewWriter runs the writer of a round in this process and plays its recorder: every
// acknowledgement is confirmed, and G comes once the job has enough of them. on sees every
// line; once it has returned false the recorder is gone, and it only sees the rest.
func reviewWriter(t *testing.T, r Round, on func(line string) bool) {
	t.Helper()
	if err := Init(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	in, toWriter := io.Pipe()
	fromWriter, out := io.Pipe()
	done := make(chan struct{})
	go func() { _ = Write(t.Context(), r, in, out); _ = out.Close(); close(done) }()
	send := make(chan string, 1<<16)
	go func() {
		for s := range send {
			_, _ = io.WriteString(toWriter, s)
		}
		_ = toWriter.Close()
	}()
	lines, enough := bufio.NewScanner(fromWriter), false
	for lines.Scan() {
		line := lines.Text()
		if enough { // the writer may run ahead: what it still says counts too
			on(line)
			continue
		}
		var n int
		if f := strings.Fields(line); f[0] == "A" {
			_, _ = fmt.Sscan(f[2], &n)
			send <- fmt.Sprintf("C %s %d\n", f[1], n)
			if n == r.Jobs[0].MinAcks {
				send <- "G\n"
			}
		}
		if !on(line) {
			enough = true
			close(send)
		}
	}
	if !enough {
		close(send)
	}
	<-done
}

func reviewDaemonRound(t *testing.T, root string, n int) Round {
	t.Helper()
	return only(PlanRound("rehearsal", root, n, 0, Options{Daemon: true}), CaseDaemon)
}

// TestReviewADaemonThatDiesByItself (W1): behind the request for the cut the daemon goes
// away, or refuses a command, before the power does. Nothing but a fault does that: a cut
// ends the stream without a word. Such a round must not be passed over.
func TestReviewADaemonThatDiesByItself(t *testing.T) {
	useStandIn(t)
	said := ""
	reviewWriter(t, reviewDaemonRound(t, shortDir(t), 1), func(line string) bool {
		if strings.HasPrefix(line, "P daemon ") {
			for _, k := range children(os.Getpid()) {
				_ = syscall.Kill(k, syscall.SIGKILL)
			}
		}
		if said == "" && (line[0] == 'E' || line[0] == 'N') {
			said = line
		}
		return said == ""
	})
	t.Logf("the writer says %q", said)
	e := madeUp(12, Options{Trimmed: true, Daemon: true})
	for i := range e { // madeUp gives every volume 500 commands
		x := result(e, i, "first")
		e[i].Acks.Count["first"], x.Logged, x.At = firstAcks, firstAcks, firstAcks
	}
	if v := verdictOf(t, JudgeCuts(e, Options{}), "all"); v.Verdict != Pass {
		t.Fatalf("the evidence without a fault: %+v", v)
	}
	e[9].Acks.Ended, e[9].Acks.Errors = "an error", []string{said}
	vs := JudgeCuts(e, Options{})
	if v, all := verdictOf(t, vs, CaseDaemon), verdictOf(t, vs, "all"); v.Verdict == Pass || all.Verdict == Pass {
		t.Errorf("the daemon died in 1 of 12 rounds: daemon is %s, all is %s: %s", v.Verdict, all.Verdict, strings.Join(all.Why, "\n  "))
	}
}

// TestReviewACutThatMetNoStart (W2): the point is called daemon.starts. Two recordings, one
// with a start open at the cut and one in which the daemon was never started again. The
// judge reads acks.json alone, so that must tell them apart.
func TestReviewACutThatMetNoStart(t *testing.T) {
	r := reviewDaemonRound(t, "/x", 2)
	if r.Jobs[0].Point != daemonStarts {
		t.Fatal(r.Jobs[0].Point)
	}
	record := func(more ...string) string {
		dir, script := t.TempDir(), "D daemon starts\nD daemon ready\n"
		for n := 1; n <= r.Jobs[0].MinAcks; n++ {
			script += fmt.Sprintf("A daemon %d\n", n)
		}
		script += "P daemon daemon.starts\n" + strings.Join(more, "")
		in, w := io.Pipe()
		go func() {
			_, _ = io.WriteString(w, script)
			for {
				if _, err := os.Stat(filepath.Join(dir, CutRequest)); err == nil {
					break
				}
				time.Sleep(time.Millisecond)
			}
			_ = os.WriteFile(filepath.Join(dir, CutDone), nil, 0o600)
		}()
		a, err := Record(t.Context(), r, dir, in, io.Discard, RecordTimes{Ready: time.Minute, Hold: time.Minute, Lead: 50 * time.Millisecond, Cut: time.Minute, Drain: 50 * time.Millisecond})
		if err != nil || a.Ended != EndedByCut || !a.CutAsked {
			t.Fatalf("%v %+v", err, a)
		}
		a.Held = nil // a time
		raw, _ := json.Marshal(a)
		return string(raw)
	}
	if in, not := record("D daemon starts\n"), record(); in == not {
		t.Error("acks.json is the same with and without a start at the cut: 6 rounds without one give PASS daemon")
	}
}

// TestReviewHalfAFrameUnderTheRecorder (W3): the daemon that is started after a kill refuses
// half a frame. For every other job that is a torn tail (T), no loss.
func TestReviewHalfAFrameUnderTheRecorder(t *testing.T) {
	var b strings.Builder
	w := &writer{out: &b}
	w.miss(reviewDaemonRound(t, "/x", 2).Jobs[0], fmt.Errorf("the start after a kill behind command 7: the daemon did not start: exit status 1: incomplete journal tail segments/1-open.hfj at 5 of 9"))
	if !strings.HasPrefix(b.String(), "T ") {
		t.Errorf("reported as a refused start, which is a FAIL: %q", b.String())
	}
}

// TestReviewRepairHidesNoLoss: the volume ends in half a frame, and it is three commands
// short of the log. volume-repair-tail makes it start again; that must not make the loss a
// torn tail, which is no failure.
func TestReviewRepairHidesNoLoss(t *testing.T) {
	useStandIn(t)
	r, logged := reviewDaemonRound(t, shortDir(t), 1), 0
	reviewWriter(t, r, func(line string) bool {
		if strings.HasPrefix(line, "A ") {
			logged++
		}
		return !strings.HasPrefix(line, "P daemon ")
	})
	files, err := journalFiles(daemonVolume(r.Jobs[0].Dir))
	if err != nil {
		t.Fatal(err)
	}
	last := files[len(files)-1]
	st, err := os.Stat(last)
	if err == nil {
		err = os.Truncate(last, st.Size()-5)
	}
	if err != nil {
		t.Fatal(err)
	}
	x := verifyDaemon(t.Context(), r.Jobs[0], logged+Window+3)
	t.Logf("%s at %d of %d, tail %+v: %.200s", x.Outcome, x.At, x.Logged, x.Tail, x.Error)
	if x.Outcome != OutcomeLost || x.Tail == nil {
		t.Errorf("%+v", x)
	}
}

// TestReviewFirstTrimHasMoreThanOneSegment: a start also trims to its own anchor. If that
// were later than the floor of the trim that was cut, a second segment would say nothing
// of that trim. So the trim itself has to have several, and this counts them.
func TestReviewFirstTrimHasMoreThanOneSegment(t *testing.T) {
	r := only(PlanRound("rehearsal", t.TempDir(), 2, 0, Options{Trimmed: true}), CaseFirstTrim)
	if err := Init(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	j := r.Jobs[0]
	w := &writer{out: io.Discard, confirmed: map[string]int{j.Name: maxOps}, armed: make(chan struct{})}
	s, err := w.withoutTrim(t.Context(), j)
	if err != nil {
		t.Fatal(err)
	}
	reg, ctl := failpoint.NewForTesting()
	first, err := ctl.Enable(failpoint.StorageTrimBeforeUnlink, failpoint.Rule{Action: failpoint.Block, Nth: 1})
	if err != nil {
		t.Fatal(err)
	}
	before := 0
	go func() {
		<-first.Triggered()
		files, _ := journalFiles(j.Dir)
		before = len(files)
		first.Release()
	}()
	c, err := openVolume(t.Context(), j, nfsdev.GateOptions{Failpoints: reg})
	if err != nil {
		t.Fatal(err)
	}
	for n := 0; c.v.Service.Trim().Trims == 0 && n < 2000; n++ {
		if err := c.run(s.Next()); err != nil {
			t.Fatal(err)
		}
	}
	st := c.v.Service.Trim()
	t.Logf("%d segments before the first trim, %d trims took %d", before, st.Trims, st.Removed)
	if st.Removed < 2 {
		t.Errorf("the first trim takes %d segment", st.Removed)
	}
	if err := c.v.Close(); err != nil {
		t.Fatal(err)
	}
}

// TestReviewSecondWindowHasEveryPoint (W4): the sheet sends a window without enough samples to
// rounds 13 to 20. They must offer every point that the first one may lack.
func TestReviewSecondWindowHasEveryPoint(t *testing.T) {
	seen := map[string]int{}
	for n := 13; n <= 20; n++ {
		logged := 9
		if n == 13 {
			logged = 0 // the volume of round 12 belongs to the other window
		}
		for _, j := range PlanRound("r", "/x", n, logged, Options{Trimmed: true, Daemon: true}).Jobs {
			seen[j.Case+" "+j.Point]++
		}
	}
	for c, points := range map[string][]string{CaseTrimmedStart: trimmedStartPoints, CaseFirstTrim: firstTrimPoints, CaseDaemon: daemonPoints} {
		for _, p := range points {
			if seen[c+" "+p] == 0 {
				t.Errorf("rounds 13 to 20 have no %s at %s", c, p)
			}
		}
	}
	t.Log(seen)
}

// TestReviewRealDaemonLock (question 4): FreeBSD answers ECONNREFUSED also for a socket whose
// queue is full, so the socket of a living daemon could go. Then the volume's lock has to
// keep the second one out, and the first one serves on.
func TestReviewRealDaemonLock(t *testing.T) {
	if os.Getenv("HFS_POWERCUT_LOOP") != "1" {
		t.Skip("set HFS_POWERCUT_LOOP=1 (root: reserved ports and two addresses on lo)")
	}
	realDaemon(t)
	dir := reviewDaemonRound(t, shortDir(t), 1).Jobs[0].Dir
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := initDaemon(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	d, err := serveDaemon(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := serveDaemon(dir, nil); err == nil || !strings.Contains(err.Error(), "still answers") {
		t.Errorf("a second daemon beside a living one: %v", err)
	}
	// A daemon that stands still, too: it does not accept, but its socket is there.
	_ = d.cmd.Process.Signal(syscall.SIGSTOP)
	if err := removeStaleSocket(dir); err == nil || !strings.Contains(err.Error(), "still answers") {
		t.Errorf("the socket of a daemon that stands still: %v", err)
	}
	_ = d.cmd.Process.Signal(syscall.SIGCONT)
	names, _ := filepath.Glob(filepath.Join(dir, "control", "admin-*.sock"))
	if len(names) != 1 {
		t.Fatal(names)
	}
	if err := os.Remove(names[0]); err != nil { // as if it had refused
		t.Fatal(err)
	}
	_, err = serveDaemon(dir, nil)
	t.Logf("the second daemon says: %v", err)
	if err == nil || !strings.Contains(err.Error(), "did not start") {
		t.Error("two daemons on one volume")
	}
	if err := d.client.run(Op{Kind: "create", Name: "still-here"}); err != nil {
		t.Errorf("the first daemon: %v", err)
	}
	if err := d.stop(); err != nil {
		t.Error(err)
	}
}

// TestReviewShareOfStarts measures how much of the time a daemon.starts job has a start
// open: that is the chance of a cut to fall into one.
func TestReviewShareOfStarts(t *testing.T) {
	if os.Getenv("HFS_POWERCUT_LOOP") != "1" {
		t.Skip("set HFS_POWERCUT_LOOP=1 (root: reserved ports and two addresses on lo)")
	}
	realDaemon(t)
	var held, since time.Time
	var open time.Duration
	starts := 0
	reviewWriter(t, reviewDaemonRound(t, shortDir(t), 2), func(line string) bool {
		now := time.Now()
		switch {
		case line[0] == 'E' || line[0] == 'N':
			t.Error(line)
			return false
		case strings.HasPrefix(line, "P "):
			held = now
			t.Log("held")
		case line == "D daemon starts":
			since = now
		case line == "D daemon ready" && !held.IsZero():
			open += now.Sub(since)
			starts++
		}
		return held.IsZero() || now.Sub(held) < 20*time.Second
	})
	t.Logf("%d starts in 20 s, %.0f%% of the time in a start", starts, open.Seconds()/20*100)
	if starts < 10 {
		t.Error("too few starts")
	}
}

// TestReviewNothingToRedoIsNoFinding (W6): the cut came right behind a checkpoint, so the
// start has no frame to redo and does not come to every point. The judge excuses that at
// recover.redo-write. At any other point it must be excused too, or the start must stand.
func TestReviewNothingToRedoIsNoFinding(t *testing.T) {
	root := t.TempDir()
	r := only(PlanRound("rehearsal", root, 1, 0, Options{Trimmed: true}), CaseTrimmedStart)
	if err := Init(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	c, err := openVolume(t.Context(), r.Jobs[0], nfsdev.GateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	s := r.Jobs[0].script()
	for range rotateAcks {
		if err := c.run(s.Next()); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.v.Close(); err != nil { // leaves the checkpoint at the journal's end
		t.Fatal(err)
	}
	for _, p := range trimmedStartPoints {
		j := only(PlanRound("rehearsal", root, 2, rotateAcks, Options{Trimmed: true}), CaseTrimmedStart).Jobs[1]
		to := filepath.Join(t.TempDir(), "copy")
		if err := os.CopyFS(to, os.DirFS(j.Dir)); err != nil {
			t.Fatal(err)
		}
		if err := private(to); err != nil {
			t.Fatal(err)
		}
		j.Dir, j.Point = to, p
		out, in := io.Pipe()
		w := &writer{out: in, armed: make(chan struct{})}
		close(w.armed)
		go func() { _ = w.start(t.Context(), j) }()
		line, _ := bufio.NewReader(out).ReadString('\n')
		line = strings.TrimSpace(line)
		why, passed := strings.CutPrefix(line, "B start ")
		t.Logf("%s: %q", p, line)
		if passed && !harmless(j, why, nil, 0) {
			t.Errorf("%s: a finding, for which the whole run can never be a PASS: %s", p, why)
		}
	}
}
