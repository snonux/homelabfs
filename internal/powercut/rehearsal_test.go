package powercut

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// The rehearsals run whole rounds without the lab. The writer is this test
// binary again, a process of its own, for only a process can be cut.
const childEnv = "HFS_POWERCUT_CHILD"

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && slices.Contains([]string{"node-init", "volume-init", "nfs-serve", "volume-repair-tail"}, os.Args[1]) {
		if err := standIn(os.Args[1:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	path := os.Getenv(childEnv)
	if path == "" {
		os.Exit(m.Run())
	}
	var r Round
	err := ReadJSON(path, &r)
	if err == nil {
		err = Write(context.Background(), r, os.Stdin, os.Stdout)
	}
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}

// forks keeps the start of a program apart from a verification in this process.
// A child has every open file until its exec, also the lock of a volume that is
// closed meanwhile, and the next start of that volume would find it in use. In the
// lab a process that opens volumes starts no program.
var forks sync.RWMutex

func start(cmd *exec.Cmd) error {
	forks.Lock()
	defer forks.Unlock()
	return cmd.Start()
}

// output runs a program and returns what it wrote.
func output(name string, args ...string) (string, error) {
	var b bytes.Buffer
	cmd := exec.Command(name, args...)
	cmd.Stdout, cmd.Stderr = &b, &b
	err := start(cmd)
	if err == nil {
		err = cmd.Wait()
	}
	return b.String(), err
}

// rehearse makes the volumes of one round, runs it and calls cut where the
// driver stops the guest. mounts, if any, runs in between, as in the lab.
func rehearse(t *testing.T, r Round, mounts func(), cut func(*os.Process)) RoundEvidence {
	t.Helper()
	if err := Init(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	if mounts != nil {
		mounts()
	}
	dir := t.TempDir()
	plan := filepath.Join(dir, "round.json")
	if err := WriteJSON(plan, r); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), childEnv+"="+plan)
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := start(cmd); err != nil {
		t.Fatal(err)
	}
	record := &Cut{PID: cmd.Process.Pid, Start: "rehearsal", BootBefore: fmt.Sprint("boot ", r.Number), BootAfter: fmt.Sprint("boot ", r.Number+1)}
	done := cutOnRequest(t, dir, cmd.Process, record, cut)
	times := DefaultTimes()
	times.Drain = 200 * time.Millisecond
	a, err := Record(t.Context(), r, dir, out, in, times)
	done()
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	if err != nil {
		t.Fatal(err)
	}
	forks.RLock()
	results, err := Verify(t.Context(), r, a)
	forks.RUnlock()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("round %d: held %v, acknowledged %v, ended by %q %v", r.Number, a.Held, a.Count, a.Ended, a.Errors)
	return RoundEvidence{Round: r, Acks: a, Results: results, Cut: record}
}

// cutOnRequest plays the driver: it cuts when the recorder asks for it. The
// function it returns ends it.
func cutOnRequest(t *testing.T, dir string, p *os.Process, record *Cut, cut func(*os.Process)) func() {
	stop, driver := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(driver)
		for {
			if _, err := os.Stat(filepath.Join(dir, CutRequest)); err == nil {
				break
			}
			select {
			case <-stop:
				return
			case <-time.After(5 * time.Millisecond):
			}
		}
		record.AskedMS = time.Now().UnixMilli()
		cut(p)
		record.GoneMS = time.Now().UnixMilli()
		if err := os.WriteFile(filepath.Join(dir, CutDone), nil, 0o600); err != nil {
			t.Error(err)
		}
	}()
	return func() {
		close(stop)
		<-driver
	}
}

// trimRound is a round with the trim cases that this build can hold: without
// task ub5 the pace and pointer jobs are left out, and the judge says so.
func trimRound(root string, n, logged int) Round {
	r := PlanRound("rehearsal", root, n, logged, Options{Trim: true})
	if r.Supported() != nil {
		r.Jobs = slices.DeleteFunc(r.Jobs, func(j Job) bool { return j.Case == CasePace || j.Case == CasePointer })
	}
	return r
}

// openLast opens the left volume of a chain's last round, as the driver does.
func openLast(t *testing.T, e *RoundEvidence) {
	t.Helper()
	forks.RLock()
	r, err := VerifyLeft(t.Context(), e.Round, e.Acks)
	forks.RUnlock()
	if err != nil {
		t.Error(err)
	}
	e.Results = append(e.Results, r)
}

// chains runs independent chains of rounds side by side, for a round needs only
// the one before it.
func chains(t *testing.T, starts []int, length int, chain func(t *testing.T, first, last int) []RoundEvidence) []RoundEvidence {
	t.Helper()
	parts := make([][]RoundEvidence, len(starts))
	t.Run("chains", func(t *testing.T) {
		for i, first := range starts {
			t.Run(fmt.Sprintf("from round %d", first), func(t *testing.T) {
				t.Parallel()
				parts[i] = chain(t, first, first+length-1)
			})
		}
	})
	return slices.Concat(parts...)
}

// TestKillKeepsEveryAcknowledgement: a killed writer loses nothing, because
// the kernel keeps what it wrote. So every volume is whole, also the one that
// is killed again in its next start, or has a torn tail with every
// acknowledgement in front of it (as JudgeCuts), and the judge refuses such rounds as
// blunt: a kill is no power cut. A start may rebuild instead of standing at its
// point, which the moment of the kill decides, but one at least has to stand
// there: if none does, further chains get their chance.
func TestKillKeepsEveryAcknowledgement(t *testing.T) {
	starts := []int{1, 3}
	if testing.Short() {
		starts = starts[:1]
	}
	all := chains(t, starts, 2, killChain)
	for first := 5; heldStarts(all) == 0 && first <= 11 && !t.Failed(); first += 2 {
		all = append(all, chains(t, []int{first}, 2, killChain)...)
	}
	if heldStarts(all) == 0 {
		t.Error("no start stood at its point")
	}
	v := verdictOf(t, JudgeCuts(all, Options{Trim: true}), "all")
	if strings.Contains(strings.Join(v.Why, "\n"), "nobody opened") {
		t.Errorf("%+v", v)
	}
	if v.Verdict != Inconclusive || !strings.Contains(strings.Join(v.Why, "\n"), "blunt") {
		t.Errorf("%+v", v)
	}
}

// heldStarts counts the start jobs that stood at their point.
func heldStarts(rounds []RoundEvidence) (n int) {
	for _, e := range rounds {
		if _, ok := e.Acks.Held["start"]; ok {
			n++
		}
	}
	return n
}

func killChain(t *testing.T, first, last int) []RoundEvidence {
	var all []RoundEvidence
	root, logged := t.TempDir(), 0
	for n := first; n <= last; n++ {
		e := rehearse(t, trimRound(root, n, logged), nil, func(p *os.Process) { _ = p.Kill() })
		logged = e.Acks.Count["left"]
		if len(e.Acks.Errors) > 0 || !e.Acks.CutAsked || e.Acks.Ended != EndedByCut {
			t.Fatalf("round %d: %+v", n, e.Acks)
		}
		for _, j := range e.Round.Jobs {
			// What JudgeCuts accepts and no more: a rebuild for a rewritten
			// block, or a start that met the torn tail of the volume before it.
			if m := e.Acks.Missed[j.Name]; neverStood(e, j) {
				t.Errorf("round %d: %s never stood at %s: %s%s: %s", n, j.Name, j.Point, m.Error, m.Why, m.Block)
			}
		}
		if n == last {
			openLast(t, &e)
		}
		for _, r := range e.Results {
			// A torn tail is no loss when every acknowledgement is in front of
			// it (killResult, as judge.go); a lost acknowledgement always is.
			torn, wrong := killResult(r)
			if wrong == "" && r.Fallback != "" && !harmless(Job{}, r.Fallback, r.Block, e.Acks.syncedTo(r.Job).against(r.Block)) {
				wrong = "rebuilt: " + r.Fallback
			}
			if wrong != "" {
				t.Errorf("round %d: %s: %+v: %s", n, wrong, r, r.Block)
			} else if torn {
				t.Logf("round %d: %s: a torn tail at %d of %d, every acknowledgement in front of it", n, r.Job, r.Tail.At, r.Tail.Size)
			}
		}
		all = append(all, e)
	}
	return all
}

// neverStood: job j of a killed round did not stand at its point, and nothing
// excuses that. A start rebuilds if a block was rewritten after the last
// checkpoint, and says so: that one reason is accepted. So is a start refused
// for the torn tail of the volume before it, which JudgeCuts counts (Miss.Torn)
// and killResult checks.
func neverStood(e RoundEvidence, j Job) bool {
	m := e.Acks.Missed[j.Name]
	return j.Point != "" && !e.held(j) && !m.Torn && (!j.Resume || m.Error != "" || !harmless(j, m.Why, m.Block, 0))
}

// TestNeverStood: a start refused for a torn tail is excused; refused for any
// other reason, or another job that missed its point, it is not.
func TestNeverStood(t *testing.T) {
	refused := "nfsdev: replay into workspace w: incomplete journal tail s at 60337 of 60345"
	for _, tc := range []struct {
		name string
		job  Job
		miss Miss
		want bool
	}{
		{"a start that met a torn tail", Job{Name: "start", Point: "p", Resume: true}, Miss{Error: refused, Torn: true}, false},
		{"a start refused otherwise", Job{Name: "start", Point: "p", Resume: true}, Miss{Error: refused}, true},
		{"a job that does not start, torn or not", Job{Name: "trim", Point: "p"}, Miss{Torn: true}, false},
		{"a job that does not start, missed", Job{Name: "trim", Point: "p"}, Miss{Why: "x"}, true},
		{"a start that rebuilt for no rewritten block", Job{Name: "start", Point: "p", Resume: true}, Miss{Why: "x"}, true},
	} {
		e := RoundEvidence{Acks: &Acks{Missed: map[string]Miss{tc.job.Name: tc.miss}}}
		if got := neverStood(e, tc.job); got != tc.want {
			t.Errorf("%s: neverStood %v, want %v", tc.name, got, tc.want)
		}
	}
}

// killResult judges one volume of a killed round as JudgeCuts does: whole, or
// a torn tail that the start refused and the copy without it proves (counted,
// with torn true), and every acknowledged operation there. wrong says what is
// not so. A rebuild (Fallback) needs the round's sync point, so killChain
// judges it, as main does.
func killResult(r Result) (torn bool, wrong string) {
	switch {
	case r.Streams != nil && r.Outcome != OutcomeOK: // frames: a stream lost an acknowledged one
		return false, fmt.Sprintf("outcome %q", r.Outcome)
	case r.Streams == nil && !keeps(r, r.Logged):
		return false, fmt.Sprintf("outcome %q, state after %d operations, %d acknowledged", r.Outcome, r.At, r.Logged)
	}
	return r.Outcome == OutcomeTorn, ""
}

// TestKillResult: a torn tail is no loss for a kill either, but a lost
// acknowledgement still is, torn or not.
func TestKillResult(t *testing.T) {
	tail := &Tail{File: "s", At: 738, Size: 985}
	for _, tc := range []struct {
		name  string
		r     Result
		torn  bool
		wrong bool
	}{
		{"whole", Result{Outcome: OutcomeOK, Logged: 300, At: 301}, false, false},
		{"a torn tail, all acknowledged", Result{Outcome: OutcomeTorn, Tail: tail, Logged: 300, At: 300}, true, false},
		{"a torn tail and a lost acknowledgement", Result{Outcome: OutcomeTorn, Tail: tail, Logged: 300, At: 280}, false, true},
		{"torn without its tail", Result{Outcome: OutcomeTorn, Logged: 300, At: 300}, false, true},
		{"lost", Result{Outcome: OutcomeLost, Logged: 300, At: 280}, false, true},
		{"refused", Result{Outcome: OutcomeRefused, Logged: 300, At: -1}, false, true},
		{"too new", Result{Outcome: OutcomeTorn, Tail: tail, Logged: 300, At: 300 + Window + 1}, false, true},
		{"frames, whole", Result{Outcome: OutcomeOK, Streams: []Stream{{Whole: 5, Logged: 5}}}, false, false},
		{"frames, a lost acknowledgement", Result{Outcome: OutcomeLost, Streams: []Stream{{Whole: 4, Logged: 5}}}, false, true},
	} {
		torn, wrong := killResult(tc.r)
		if torn != tc.torn || (wrong != "") != tc.wrong {
			t.Errorf("%s: torn %v, wrong %q", tc.name, torn, wrong)
		}
	}
}

// TestKillInUndo kills the writer at each point of the undo of a failed journal
// write (task gc5), on a tmpfs that runs full, and opens the volume with more
// room. Without gc5 nothing is undone: the job says why it never stood at its
// point, and that is no sample.
func TestKillInUndo(t *testing.T) {
	if os.Getenv("HFS_POWERCUT_LOOP") != "1" {
		t.Skip("set HFS_POWERCUT_LOOP=1 (root, mounts a tmpfs)")
	}
	all := chains(t, []int{1, 2, 3, 4, 5, 6}, 1, func(t *testing.T, n, _ int) []RoundEvidence {
		root := t.TempDir()
		r := PlanRound("rehearsal", root, n, 0, Options{Undo: true})
		r.Jobs = slices.DeleteFunc(r.Jobs, func(j Job) bool { return j.Case != CaseUndo && j.Case != CaseControl })
		job := &r.Jobs[slices.IndexFunc(r.Jobs, func(j Job) bool { return j.Case == CaseUndo })]
		job.Filler = 1<<20 + int64(n)*placeStep // a small tmpfs
		vol := job.Dir
		if err := os.MkdirAll(filepath.Dir(vol), 0o700); err != nil {
			t.Fatal(err)
		}
		mount := func(dir, options string) {
			if out, err := output("mount", "-t", "tmpfs", "-o", options, "tmpfs", dir); err != nil {
				t.Errorf("mount: %v: %s", err, out)
			}
		}
		mount(filepath.Dir(vol), "size=24m")
		t.Cleanup(func() { _, _ = output("umount", filepath.Join(vol, "workspaces"), filepath.Dir(vol)) })
		// Only the journal runs full.
		room := func() { mount(filepath.Join(vol, "workspaces"), "size=256m,mode=700") }
		e := rehearse(t, r, room, func(p *os.Process) {
			_ = p.Kill()
			mount(filepath.Dir(vol), "remount,size=256m")
		})
		x := e.Results[slices.IndexFunc(e.Results, func(r Result) bool { return r.Job == "undo" })]
		t.Logf("round %d: missed %v, %s after %d of %d, torn %v", n, e.Acks.Missed, x.Outcome, x.At, x.Logged, x.Tail != nil)
		return []RoundEvidence{e}
	})
	held := 0
	for _, e := range all {
		held += len(e.Acks.Held)
	}
	v := verdictOf(t, JudgeCuts(all, Options{}), CaseUndo)
	if v.Verdict != Inconclusive || held != 0 && held != len(all) || held == 0 && !strings.Contains(strings.Join(v.Why, "\n"), "never stood at segment.") {
		t.Errorf("held %d: %+v", held, v)
	}
}

// TestLoopCut cuts for real, below a file system: ext4 on a loop device whose
// file lies in memory. The writer is stopped, the file is copied as soon as
// the device is idle, and the copy is mounted in place of the original. It
// holds what the file system wrote out and nothing of what was only cached.
// It needs root and loop devices, so it runs only with HFS_POWERCUT_LOOP=1.
// It cannot show a cut inside one write: the device finishes its writes. But
// ext4 can leave zeros behind the last synced byte of a file, and a start is
// then refused although nothing is lost. That is a fault of ours, not of ext4,
// and work for task 9c5; ZFS is not expected to leave such ends. This rehearsal,
// and nothing else, excuses it if everything acknowledged is in front of the
// zeros. A FINDING is not excused. An identity.json that a cut left empty is none:
// the redo completes it (4d5, Power-cut.md section 9).
func TestLoopCut(t *testing.T) {
	if os.Getenv("HFS_POWERCUT_LOOP") != "1" {
		t.Skip("set HFS_POWERCUT_LOOP=1 (root, loop devices, 6 GiB in /dev/shm)")
	}
	all := chains(t, []int{1, 7}, 6, func(t *testing.T, first, last int) []RoundEvidence {
		l := newLoop(t)
		var all []RoundEvidence
		logged := 0
		for n := first; n <= last; n++ {
			e := rehearse(t, trimRound(l.root, n, logged), nil, l.cut)
			logged = e.Acks.Count["left"]
			if n == last {
				openLast(t, &e)
			}
			all = append(all, e)
			l.tidy(e.Round)
		}
		return all
	})
	for _, e := range all {
		excuseZeros(t, e)
	}
	whole := PlanRound("rehearsal", "/x", 1, 0, Options{Trim: true}).Supported() == nil
	for _, v := range JudgeCuts(all, Options{Trim: true}) {
		t.Logf("%s: %s\n  %s", v.Name, v.Verdict, strings.Join(v.Why, "\n  "))
		lacks := !whole && (v.Name == CasePace || v.Name == CasePointer || v.Name == "all")
		if v.Verdict != Pass && v.Verdict != Counted && (!lacks || v.Verdict != Inconclusive) {
			t.Errorf("%s is %s", v.Name, v.Verdict)
		}
	}
}

// excuseZeros is the excuse of the rehearsals on ext4, and of nothing else.
func excuseZeros(t *testing.T, e RoundEvidence) {
	t.Helper()
	for i, r := range e.Results {
		if r.Zeros == nil {
			continue
		}
		t.Logf("round %d %s: zeros from %d to %d of the journal, state after %d of %d", e.Round.Number, r.Job, r.Zeros.At, r.Zeros.Size, r.At, r.Logged)
		e.Results[i].Outcome, e.Results[i].Tail = OutcomeTorn, r.Zeros
		if m, ok := e.Acks.Missed[r.Job]; ok { // the start under the recorder met them too
			e.Acks.Missed[r.Job] = Miss{Error: m.Error, Torn: true}
		}
	}
}

// loop is one mounted loop device and the file behind it.
type loop struct {
	t            *testing.T
	shm, root    string
	device, file string
	copies       int
}

func newLoop(t *testing.T) *loop {
	shm, err := os.MkdirTemp("/dev/shm", "powercut-")
	if err != nil {
		t.Fatal(err)
	}
	l := &loop{t: t, shm: shm, root: shortDir(t), file: filepath.Join(shm, "0.img")}
	t.Cleanup(func() {
		l.unmount()
		_ = os.RemoveAll(shm)
	})
	l.run("truncate", "-s", "3G", l.file)
	l.run("mkfs.ext4", "-q", "-E", "nodiscard", l.file)
	l.mount()
	return l
}

func (l *loop) run(name string, args ...string) string {
	l.t.Helper()
	out, err := output(name, args...)
	if err != nil {
		l.t.Fatalf("%s %v: %v: %s", name, args, err, out)
	}
	return strings.TrimSpace(out)
}

// mount attaches the file. A long commit interval keeps ext4 from writing out
// on its own what nobody synced.
func (l *loop) mount() {
	l.device = l.run("losetup", "--find", "--show", l.file)
	l.run("mount", "-o", "commit=300", l.device, l.root)
}

func (l *loop) unmount() {
	if l.device == "" {
		return
	}
	l.run("umount", l.root)
	l.run("losetup", "--detach", l.device)
	l.device = ""
}

// stat is the device's counters; the ninth field is what is in flight.
func (l *loop) stat() []string {
	raw, err := os.ReadFile(filepath.Join("/sys/block", filepath.Base(l.device), "stat"))
	if err != nil {
		l.t.Error(err)
		return make([]string, 9)
	}
	return strings.Fields(string(raw))
}

// cut stops the writer, copies the idle device and goes on with the copy.
func (l *loop) cut(p *os.Process) {
	kill := stopAll(p) // the daemon of a daemon job too
	l.copies++
	next := filepath.Join(l.shm, fmt.Sprintf("%d.img", l.copies))
	for {
		before := l.stat()
		l.run("cp", "--sparse=always", l.file, next)
		// A write during the copy would mix two states.
		if after := l.stat(); before[8] == "0" && strings.Join(before, " ") == strings.Join(after, " ") {
			break
		}
	}
	kill()
	l.unmount()
	if err := os.Remove(l.file); err != nil {
		l.t.Error(err)
	}
	l.file = next
	l.mount()
}

// tidy makes room: a round's directories are not needed once it is verified,
// except the volume that the next round starts.
func (l *loop) tidy(r Round) {
	for _, j := range r.Jobs {
		if !j.Left {
			_ = os.RemoveAll(j.Dir)
		}
	}
}
