package powercut

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/storage"
)

// The review of rc5-daemon-reasons (REVIEW-rc5-reasons.md): what the judge learns from
// daemon.log about the two starts after a cut. Its findings F1 to F4 are cured, and the tests
// that held them are turned round.

const (
	// tearSecondEnv names a file that counts the starts of the stand-in. At the third one
	// the journal loses its last bytes first: the start after the clean stop meets that.
	tearSecondEnv = "HFS_REASONS_TEAR"
	// realEnv names a built homelabfs for TestReasonsOfARealDaemon.
	realEnv = "HFS_REASONS_DAEMON"
	reusing = `fsservice: start: reuse reused=true refused="" fallbacks=0 redo_unverified=0 last_redo_unverified=0 records=[]`
)

// init runs in the stand-in before its main (TestMain), as it is this binary again.
func init() {
	count := os.Getenv(tearSecondEnv)
	if count == "" || len(os.Args) < 2 || os.Args[1] != "nfs-serve" {
		return
	}
	seen, _ := os.ReadFile(count)
	if err := os.WriteFile(count, append(seen, '.'), 0o600); err != nil {
		panic(err)
	}
	if len(seen) != 1 {
		return
	}
	dir := daemonVolume(filepath.Dir(count))
	files, err := journalFiles(dir)
	if err != nil {
		panic(err)
	}
	last := files[len(files)-1]
	info, err := os.Stat(last)
	if err == nil {
		err = os.Truncate(last, info.Size()-5)
	}
	if err != nil {
		panic(err)
	}
}

func appendLog(t *testing.T, dir, text string) {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(dir, "daemon.log"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err == nil {
		_, err = f.WriteString(text)
		err = errors.Join(err, f.Close())
	}
	if err != nil {
		t.Fatal(err)
	}
}

// TestReasonsLogCutInALine: the cut left the log in the middle of a line, at each byte of a
// start line that says "reused". Neither the half line nor what the next start puts behind it
// speaks for the next start, unless that start says it itself.
func TestReasonsLogCutInALine(t *testing.T) {
	for n := range len(reusing) + 1 {
		dir := t.TempDir()
		appendLog(t, dir, reusing+"\n"+reusing[:n])
		from, sized := logEnd(dir)
		appendLog(t, dir, reusing[n:]+"\nother words\n") // the rest alone is no line, but from its first byte on
		if s, err := startSaid(dir, from, sized); (err == nil) != (n == 0) {
			t.Fatalf("cut at %d: %+v, %v", n, s, err)
		}
		from, sized = logEnd(dir)
		appendLog(t, dir, strings.Replace(reusing, "unverified=0", "unverified=7", 1)+"\n")
		if s, err := startSaid(dir, from, sized); err != nil || !s.reused || s.unverified != 7 {
			t.Fatalf("cut at %d, the start behind it: %+v, %v", n, s, err)
		}
	}
}

// TestReasonsLogThatShrank: a log that became shorter than it was before the start says
// nothing. One that was replaced by a longer one with older lines does speak for the start:
// nothing in the window does that between the two looks, and nothing notices it.
func TestReasonsLogThatShrank(t *testing.T) {
	dir := t.TempDir()
	appendLog(t, dir, reusing+"\n")
	from, sized := logEnd(dir)
	name := filepath.Join(dir, "daemon.log")
	if err := os.WriteFile(name, []byte("new\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if s, err := startSaid(dir, from, sized); err == nil {
		t.Errorf("a rotated log: %+v", s)
	}
	pad := strings.Repeat("x", len(reusing))
	if err := os.WriteFile(name, []byte(pad+"\n"+reusing+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if s, err := startSaid(dir, from, sized); err != nil || !s.reused {
		t.Errorf("the limit has moved: %+v, %v", s, err)
	}
}

// TestReasonsSilentBehindHalfALine is the whole way: the log of the time before the cut is
// full of good lines and ends inside one, and the daemon after the cut says nothing.
func TestReasonsSilentBehindHalfALine(t *testing.T) {
	j, n := trimmedDaemon(t)
	appendLog(t, j.Dir, reusing+"\n"+reusing[:40])
	r := verifyDaemon(t.Context(), j, n)
	if r.Outcome != OutcomeOK || !r.Reused || r.Unmeasured != "" {
		t.Errorf("a daemon that speaks: %+v", r)
	}
	appendLog(t, j.Dir, reusing)
	t.Setenv(silentEnv, "1")
	r = verifyDaemon(t.Context(), j, n+after)
	if r.Outcome != OutcomeOK || r.Reused || strings.Count(r.Unmeasured, silentStart) != 2 {
		t.Errorf("a silent daemon: %+v", r)
	}
}

// daemonFormat is the format of the line in the daemon's own source.
func daemonFormat(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("../fsservice/reuse.go")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`logf\(("fsservice: start: reuse [^\n]*"),\n`).FindSubmatch(raw)
	if m == nil {
		t.Fatal("the daemon's line has another form")
	}
	format, err := strconv.Unquote(string(m[1]))
	if err != nil {
		t.Fatal(err)
	}
	return format
}

// TestReasonsLineOfTheDaemon: the daemon's own format with refusals and records that hold
// quotes, line ends, bytes that are no text, and the line itself. Each is read, whole.
func TestReasonsLineOfTheDaemon(t *testing.T) {
	format := daemonFormat(t)
	nasty := []string{"", "x", `"`, `\`, `\"`, "a\nb", "a\r\n", "\xff\xfe\x00", "\u2028é", reusing, "\n" + reusing + "\n", `" fallbacks=0 redo_unverified=9`,
		storage.ErrReuseRefused.Error() + ": redo source sequence 7: " + storage.ErrIntegrity.Error() + ": block 3", strings.Repeat(`"\`, 40000)}
	for _, refused := range nasty {
		for _, reused := range []bool{true, false} {
			for _, records := range [][]string{nil, {"a b", "] records=[", `"`}, slices.Repeat([]string{"allocation 0011 block 5"}, 5000)} {
				line := fmt.Sprintf(format, reused, refused, 1, uint64(len(records)), uint64(2), records)
				s, err := parseStart("before\n2026/12/25 10:44:52 " + line + "\nhomelabfs: " + refused + "x\n")
				if strings.Contains(refused, "\n"+reusing+"\n") {
					if err == nil { // an error text with the whole line on a line of its own makes two
						t.Errorf("two lines: %+v", s)
					}
					continue
				}
				if want := (storeTaken{reused, refused, uint64(len(records))}); err != nil || s != want {
					t.Fatalf("%.80q: %+v, %v", refused, s, err)
				}
			}
		}
	}
}

// TestReasonsWordsThatAreNoLine: a volume's name or an error that contains the line, in the
// forms in which the daemon logs such things.
func TestReasonsWordsThatAreNoLine(t *testing.T) {
	const at = "2026/12/25 10:44:52 "
	for _, line := range []string{
		at + "INFO disposable NFS front end ready volume=" + strconv.Quote(reusing),
		`time=2026-12-25T10:44:52Z level=INFO msg="x" volume_dir=` + strconv.Quote("/v/"+reusing),
		"homelabfs: recover genesis into retained workspace /v/" + reusing,
		"homelabfs: " + reusing, " " + reusing, "\t" + reusing, at + at + reusing, at + " " + reusing, "\r" + reusing,
		reusing + " ", reusing + "\r", reusing + reusing[:len(reusing)-1], strings.ToUpper(reusing),
		"fsservice: start: storage: redo epoch 3: redo_unverified=1 passes=1 []",
		strings.Replace(reusing, "true", "true false", 1), strings.Replace(reusing, `""`, `"`, 1),
	} {
		if s, err := parseStart(line + "\n"); err == nil {
			t.Errorf("%q: %+v", line, s)
		}
	}
}

// TestReasonsRetryLosesNothing: a start that half a frame refuses ends before it looks at its
// store, so its empty fields are all there is to overwrite. The log shows it: three starts
// were made after the cut, and two of them have a line.
func TestReasonsRetryLosesNothing(t *testing.T) {
	j, n := trimmedDaemon(t)
	before, err := os.ReadFile(filepath.Join(j.Dir, "daemon.log"))
	if err != nil {
		t.Fatal(err)
	}
	if r := tornDaemon(t, j, n); r.Unmeasured != "" {
		t.Errorf("%+v", r)
	}
	log, err := os.ReadFile(filepath.Join(j.Dir, "daemon.log"))
	if err != nil {
		t.Fatal(err)
	}
	said := string(log[len(before):])
	// The start of tornDaemon, then the refused one, then two.
	torn := tornText.FindStringIndex(said)
	if torn == nil {
		t.Fatal(said)
	}
	if a, b := strings.Count(said[:torn[0]], "fsservice: start: reuse"), strings.Count(said[torn[0]:], "fsservice: start: reuse"); a != 1 || b != 2 {
		t.Errorf("%d lines before the refusal, %d behind it:\n%s", a, b, said)
	}
}

// TestReasonsTornSecondStart: the first start went well, and the one after the clean stop
// finds half a frame. That is a fault. The repair and the second attempt overwrite what the
// first attempt noted; the volume must be a FAIL all the same.
func TestReasonsTornSecondStart(t *testing.T) {
	j, n := trimmedDaemon(t)
	count := filepath.Join(j.Dir, "starts")
	t.Setenv(tearSecondEnv, count)
	r := verifyDaemon(t.Context(), j, n)
	if seen, _ := os.ReadFile(count); len(seen) < 3 {
		t.Fatalf("%d starts", len(seen))
	}
	v, all := judgedAs(t, r, n)
	if v.Verdict != Fail {
		t.Errorf("%+v\n%s", r, all)
	}
	t.Logf("%s, state after %d of %d: %q", r.Outcome, r.At, n, r.Error)
}

// judgedAs is judgedWith for a result whose numbers stay as they are.
func judgedAs(t *testing.T, r Result, logged int) (Verdict, string) {
	t.Helper()
	e := madeUp(12, Options{Daemon: true})
	e[4].Acks.Count["daemon"] = logged
	*result(e, 4, "daemon") = r
	vs := JudgeCuts(e, Options{})
	return verdictOf(t, vs, CaseDaemon), said(vs)
}

// silent is a result as took and tookAgain leave it for a daemon that says nothing.
func silent() Result {
	r := Result{Job: "daemon", Outcome: OutcomeOK, Logged: 500, At: 501}
	r.took(storeTaken{}, errors.New("0 start lines"))
	r.tookAgain(storeTaken{}, errors.New("0 start lines"))
	return r
}

// TestReasonsSilentRoundsDoNotPass: one silent daemon of twelve is enough, for the case and
// for all, and each is named.
func TestReasonsSilentRoundsDoNotPass(t *testing.T) {
	for _, n := range []int{1, 4, 5} {
		e := madeUp(12, Options{Daemon: true})
		for i := range n {
			*result(e, i, "daemon") = silent()
		}
		vs := JudgeCuts(e, Options{})
		for _, v := range []Verdict{verdictOf(t, vs, CaseDaemon), verdictOf(t, vs, "all")} {
			if v.Verdict != Inconclusive || countOf(v, "FINDING round ", silentStart) != n {
				t.Errorf("%d silent: %+v", n, v)
			}
		}
	}
}

// countOf is how many reasons of a verdict begin with head and contain text.
func countOf(v Verdict, head, text string) (n int) {
	for _, why := range v.Why {
		if strings.HasPrefix(why, head) && strings.Contains(why, text) {
			n++
		}
	}
	return n
}

// TestReasonsSilenceIsNamed: also in a round that is no sample for another reason.
func TestReasonsSilenceIsNamed(t *testing.T) {
	for name, change := range map[string]func(e *RoundEvidence){
		"a round that does not count": func(e *RoundEvidence) { e.Cut.BootAfter = e.Cut.BootBefore },
		"did not run at the cut":      func(e *RoundEvidence) { e.Acks.Missed = map[string]Miss{"daemon": {Torn: true, Error: "half a frame"}} },
		"never stood at its point":    func(e *RoundEvidence) { delete(e.Acks.Held, "daemon") },
	} {
		e := madeUp(12, Options{Daemon: true})
		*result(e, 4, "daemon") = silent()
		change(&e[4])
		vs := JudgeCuts(e, Options{})
		for _, v := range []Verdict{verdictOf(t, vs, CaseDaemon), verdictOf(t, vs, "all")} {
			if v.Verdict != Inconclusive || countOf(v, "FINDING round 5 daemon: ", silentStart) != 1 {
				t.Errorf("%s: %+v", name, v)
			}
		}
	}
}

// TestReasonsEmptyFieldsDoNotPass: the fields of a tool that never asked are "not reused, and
// no reason". Only r6 may have them, by its name, and its verdict says so.
func TestReasonsEmptyFieldsDoNotPass(t *testing.T) {
	const hollow = "starts rebuilt and were not cut in their start"
	of := func(run string, change func(*Result)) (daemon, all Verdict) {
		e := madeUp(12, Options{Daemon: true})
		for i := range e {
			e[i].Round.Run = run
			change(result(e, i, "daemon"))
		}
		vs := JudgeCuts(e, Options{})
		return verdictOf(t, vs, CaseDaemon), verdictOf(t, vs, "all")
	}
	empty := func(r *Result) { r.Reused = false }
	for _, x := range []struct {
		name, run, want, why string
		findings             int
		change               func(*Result)
	}{
		{"both reused", "power-cut-20270101-r1", Pass, "12 of 12 daemon volumes went on from their kept store", 0, func(*Result) {}},
		{"empty", "power-cut-20270101-r1", Inconclusive, "0 of 12 daemon volumes went on from their kept store", 12, empty},
		{"empty in r6", neverAsked[0], Pass, "0 of 12 daemon volumes went on from their kept store, and for 12 nobody asked", 0, empty},
		{"rebuilt", "power-cut-20270101-r1", Inconclusive, "0 of 12 daemon volumes went on from their kept store", 12, func(r *Result) { r.took(storeTaken{refused: "x"}, nil) }},
		{"rebuilt in r6", neverAsked[0], Inconclusive, "0 of 12 daemon volumes went on from their kept store", 12, func(r *Result) { r.took(storeTaken{refused: "x"}, nil) }},
		{"the second start rebuilt", "power-cut-20270101-r1", Inconclusive, "0 of 12 daemon volumes went on from their kept store", 12, func(r *Result) { r.tookAgain(storeTaken{refused: "x"}, nil) }},
	} {
		d, all := of(x.run, x.change)
		if d.Verdict != x.want || all.Verdict != x.want || countOf(d, x.why, "") != 1 || countOf(d, "FINDING", "") != x.findings || countOf(d, "", hollow) != 0 {
			t.Errorf("%s: %+v\n%+v", x.name, d, all)
		}
	}
}

// TestReasonsOfR6: the evidence of r6 itself keeps its verdicts, and that of its daemon says
// that nobody asked.
func TestReasonsOfR6(t *testing.T) {
	vs, err := JudgeAll([]string{"../../docs/lab/results/20261225-power-cut-r6"}, Options{Trimmed: true, Daemon: true})
	if err != nil {
		t.Fatal(err)
	}
	if v := verdictOf(t, vs, CaseDaemon); v.Verdict != Pass || countOf(v, "0 of 12 daemon volumes", "for 12 nobody asked") != 1 || countOf(v, "12 samples", "") != 1 {
		t.Errorf("%+v", v)
	}
	if v := verdictOf(t, vs, "all"); v.Verdict != Inconclusive || countOf(v, "FINDING", "") != 0 || countOf(v, "", "is INCONCLUSIVE") != 1 {
		t.Errorf("%+v", v)
	}
}

// TestReasonsStartsBeforeTheCut: what the starts under the recorder logged, which nobody
// judges. Behind the job's point the volume is trimmed, so each of them reused its store or
// did not start, and that is a FAIL of its own.
func TestReasonsStartsBeforeTheCut(t *testing.T) {
	useStandIn(t)
	r := only(PlanRound("rehearsal", t.TempDir(), 2, 0, Options{Daemon: true}), CaseDaemon, CaseControl)
	e := rehearse(t, r, nil, cutAll)
	x := e.Results[slices.IndexFunc(e.Results, func(r Result) bool { return r.Job == "daemon" })]
	raw, err := os.ReadFile(filepath.Join(r.Jobs[0].Dir, "daemon.log"))
	if err != nil {
		t.Fatal(err)
	}
	var starts []storeTaken
	for line := range strings.Lines(string(raw)) {
		if s, err := parseStart(line); err == nil {
			starts = append(starts, s)
		}
	}
	if !e.held(r.Jobs[0]) || !x.Reused || len(starts) < 3 {
		t.Fatalf("held %v, %+v, %d starts", e.Acks.Held, x, len(starts))
	}
	for i, s := range starts {
		if s.reused != (i > 0) || s.refused != "" {
			t.Errorf("start %d of %d: %+v", i+1, len(starts), s)
		}
	}
	t.Logf("%d starts, the last two of them behind the cut", len(starts))
}

// TestReasonsOfARealDaemon: a real homelabfs, of any commit, over a volume that it trimmed:
// its lines are read after a kill and after half a frame.
func TestReasonsOfARealDaemon(t *testing.T) {
	program := os.Getenv(realEnv)
	if program == "" {
		t.Skip("set " + realEnv + " to a built homelabfs (root: the daemon takes only reserved source ports)")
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
	j := only(PlanRound("rehearsal", shortDir(t), 1, 0, Options{Daemon: true}), CaseDaemon).Jobs[0]
	if err := os.MkdirAll(filepath.Dir(j.Dir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := initDaemon(t.Context(), j.Dir); err != nil {
		t.Fatal(err)
	}
	n := killedWhenTrimmed(t, j)
	r := verifyDaemon(t.Context(), j, n)
	if r.Outcome != OutcomeOK || !r.Reused || r.Fallback != "" || r.Block != nil || r.Unmeasured != "" {
		t.Errorf("%+v", r)
	}
	if r = tornDaemon(t, j, r.At+after); r.Unmeasured != "" {
		t.Errorf("%+v", r)
	}
	raw, err := os.ReadFile(filepath.Join(j.Dir, "daemon.log"))
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(raw)) {
		if _, err := parseStart(line); err != nil && strings.Contains(line, "start: reuse") {
			t.Errorf("a line that is missed: %q", line)
		}
	}
}

// killedWhenTrimmed runs commands until the journal has lost its beginning and kills.
func killedWhenTrimmed(t *testing.T, j Job) (commands int) {
	t.Helper()
	d, err := serveDaemon(j.Dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.kill()
	s := j.script()
	for first := uint64(0); first <= 1; commands++ {
		if commands == maxOps {
			t.Fatal("no trim")
		}
		if err := d.client.run(s.Next()); err != nil {
			t.Fatal(err)
		}
		if first, err = firstFrame(daemonVolume(j.Dir)); err != nil {
			t.Fatal(err)
		}
	}
	return commands
}
