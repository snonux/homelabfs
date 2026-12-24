package powercut

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/nfsbudget"
	"git.buetow.org/homelabfs/internal/nfsfront"
	"git.buetow.org/homelabfs/internal/nfsfront/nfsdev"
)

// The tests of the daemon job run it with a stand-in: this test binary again, which knows
// the four commands that the job uses and serves a volume of nfsdev with small segments
// on 127.0.0.1. The real homelabfs refuses that address; it runs in TestLoopCutTrimmed.
const (
	programEnv = "HFS_POWERCUT_PROGRAM" // the homelabfs of a test, for its writer too
	listenEnv  = "HFS_POWERCUT_LISTEN"  // where the stand-in listens
)

func init() {
	lab := daemonHere
	daemonHere = func() (daemonEnv, error) {
		env, err := lab()
		if p := os.Getenv(programEnv); p != "" {
			env.program = p
		}
		if at := os.Getenv(listenEnv); at != "" {
			env.listen, env.client, env.reserved = at, "127.0.0.1", false
		}
		return env, err
	}
}

// useStandIn makes the stand-in the daemon of this test, on a port of its own.
func useStandIn(t *testing.T) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(listenEnv, l.Addr().String())
	t.Setenv(programEnv, os.Args[0])
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
}

// standIn is the stand-in's main. TestMain calls it for the daemon's commands.
func standIn(args []string) error {
	ctx := context.Background()
	if args[0] == "node-init" {
		fmt.Println(`{"format_version":1,"node_id":"n"}`)
		return os.Mkdir(args[2], 0o700)
	}
	raw, err := os.ReadFile(args[2])
	if err != nil {
		return err
	}
	var c struct {
		Volume string `json:"volume_dir"`
		Listen string `json:"nfs_listen"`
		Trim   bool   `json:"trim"`
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		return err
	}
	if args[0] == "volume-init" {
		return nfsdev.Init(ctx, c.Volume, 0o700)
	}
	if args[0] == "volume-repair-tail" {
		return standInRepair(ctx, c.Volume, args[len(args)-1])
	}
	if err := refuseSecond(os.Getenv("HFS_POWERCUT_REFUSE")); err != nil {
		return err
	}
	stop, end := signal.NotifyContext(ctx, syscall.SIGTERM)
	defer end()
	v, err := nfsdev.OpenGate(ctx, c.Volume, nfsbudget.Default(), nfsdev.GateOptions{Trim: c.Trim, Sizes: nfsdev.TrimSizes{SegmentBytes: 256 << 10, IntervalBytes: 128 << 10}})
	if err != nil {
		return err
	}
	s, l, err := front(v, c.Listen)
	if err != nil {
		return err
	}
	go func() { _ = s.Serve(l) }()
	fmt.Printf("{\"trim\":%v}\n", c.Trim)
	<-stop.Done()
	if err := s.Close(); err != nil {
		return err
	}
	return v.Close()
}

// refuseSecond refuses the second start, as a damaged volume would. The file counts them.
func refuseSecond(file string) error {
	if file == "" {
		return nil
	}
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	_, _ = f.WriteString("x")
	if size, err := f.Seek(0, io.SeekEnd); err != nil || size == 2 {
		return errors.New("refused for the test")
	}
	return f.Close()
}

// standInRepair says a plan, or cuts the journal at the border that the start names.
// The real command runs in TestRealDaemonCutsATornTail.
func standInRepair(ctx context.Context, dir, confirm string) error {
	if confirm != "sum" {
		_, err := fmt.Println("DRY RUN: nothing was changed.\nplan:      sum")
		return err
	}
	_, err := nfsdev.OpenGate(ctx, dir, nfsbudget.Default(), nfsdev.GateOptions{Trim: true, Sizes: nfsdev.TrimSizes{SegmentBytes: 256 << 10, IntervalBytes: 128 << 10}})
	var torn *segment.TornTail
	if !errors.As(err, &torn) {
		return fmt.Errorf("no torn tail: %w", err)
	}
	files, err := journalFiles(dir)
	if err != nil {
		return err
	}
	return os.Truncate(files[len(files)-1], torn.Boundary)
}

func front(v *nfsdev.Volume, listen string) (*nfsfront.Server, net.Listener, error) {
	s, err := nfsfront.New(nfsfront.Config{Enabled: true, Service: v.Service, FinalRefusal: v.Service, Volume: v.Info.Volume, Root: v.Info.Root,
		IOBytes: v.Info.IOBytes, Clients: []netip.Addr{netip.MustParseAddr("127.0.0.1")}, AllowUnreservedPorts: true})
	if err != nil {
		return nil, nil, err
	}
	v.Reclamation.SetReferences(s.Holds)
	l, err := net.Listen("tcp", listen)
	return s, l, err
}

// children are the processes that p has started and that still run.
func children(p int) (pids []int) {
	dirs, _ := filepath.Glob("/proc/[0-9]*/stat")
	for _, d := range dirs {
		raw, err := os.ReadFile(d)
		if err != nil {
			continue
		}
		_, rest, _ := strings.Cut(string(raw), ") ")
		if f := strings.Fields(rest); len(f) > 1 && f[0] != "Z" && f[1] == strconv.Itoa(p) {
			pid, _ := strconv.Atoi(filepath.Base(filepath.Dir(d)))
			pids = append(pids, pid)
		}
	}
	return pids
}

// stopAll stops the writer and its daemon, as a cut does, and returns what kills both.
func stopAll(p *os.Process) (kill func()) {
	_ = p.Signal(syscall.SIGSTOP)
	kids := children(p.Pid)
	for _, k := range kids {
		_ = syscall.Kill(k, syscall.SIGSTOP)
	}
	return func() {
		_ = p.Kill()
		_, _ = p.Wait()
		for _, k := range kids {
			_ = syscall.Kill(k, syscall.SIGKILL)
			for !dead(k) {
				time.Sleep(time.Millisecond)
			}
		}
	}
}

// dead reports that a process, which is no child of this one, holds no file any more. Its
// first thread is a zombie while the others still end, and those keep the files open.
func dead(pid int) bool {
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	threads, _ := os.ReadDir(fmt.Sprintf("/proc/%d/task", pid))
	return err != nil || strings.Contains(string(raw), ") Z ") && len(threads) <= 1
}

func cutAll(p *os.Process) { stopAll(p)() }

// shortDir is a TempDir with a short name: the real daemon's admin socket lies below it,
// and Linux takes 107 bytes for its name.
func shortDir(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("", "pc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(d) })
	return d
}

// only keeps the jobs of these cases in a round.
func only(r Round, cases ...string) Round {
	r.Jobs = slices.DeleteFunc(r.Jobs, func(j Job) bool { return !slices.Contains(cases, j.Case) })
	return r
}

// TestNFSClientRunsTheScript: every kind of command goes through the client, and the
// listing and the bytes that it reads are the script's.
func TestNFSClientRunsTheScript(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "v")
	if err := nfsdev.Init(t.Context(), dir, 0o700); err != nil {
		t.Fatal(err)
	}
	v, err := nfsdev.OpenWithBudget(t.Context(), dir, nfsbudget.Default())
	if err != nil {
		t.Fatal(err)
	}
	s, l, err := front(v, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.Serve(l) }()
	c, err := dialNFS(l.Addr().String(), netip.MustParseAddr("127.0.0.1"), false)
	if err != nil {
		t.Fatal(err)
	}
	script, kinds := NewScript(7), map[string]int{}
	for n := 1; n <= 200; n++ {
		o := script.Next()
		kinds[o.Kind]++
		if err := c.run(o); err != nil {
			t.Fatalf("command %d: %v", n, err)
		}
	}
	got, err := c.snapshot()
	if d := diff(got, script.Model()); err != nil || d != "" || len(kinds) != 6 {
		t.Errorf("%v %s, commands %v", err, d, kinds)
	}
	if err := c.run(Op{Kind: "unlink", Name: "nobody"}); err == nil || !strings.Contains(err.Error(), "status 2") {
		t.Errorf("a refusal reads %v", err)
	}
	if err := c.run(Op{Kind: "write", Name: "x", Data: make([]byte, nfsPiece+1)}); err == nil {
		t.Error("a write in two calls went through")
	}
	c.close()
	for _, err := range []error{s.Close(), <-done, v.Close()} {
		if err != nil {
			t.Error(err)
		}
	}
}

// TestKillDaemonRounds kills writer and daemon in both ways that the job is cut.
func TestKillDaemonRounds(t *testing.T) {
	useStandIn(t)
	for n := 1; n <= 2; n++ {
		r := only(PlanRound("rehearsal", t.TempDir(), n, 0, Options{Daemon: true}), CaseDaemon, CaseControl)
		e := rehearse(t, r, nil, cutAll)
		x := e.Results[slices.IndexFunc(e.Results, func(r Result) bool { return r.Job == "daemon" })]
		if !e.held(r.Jobs[0]) || x.Outcome != OutcomeOK || x.Unmeasured != "" || x.At < x.Logged {
			t.Errorf("round %d: held %v, %+v", n, e.Acks.Held, x)
		}
		v := verdictOf(t, JudgeCuts([]RoundEvidence{e}, Options{}), CaseDaemon)
		if v.Verdict != Inconclusive { // blunt, and one round
			t.Errorf("%+v", v)
		}
	}
}

// TestDaemonJobSaysWhatItSaw: a volume that lost a write, one whose journal still has its
// beginning, and a daemon that does not start.
func TestDaemonJobSaysWhatItSaw(t *testing.T) {
	useStandIn(t)
	j := only(PlanRound("rehearsal", t.TempDir(), 1, 0, Options{Daemon: true}), CaseDaemon).Jobs[0]
	if err := os.MkdirAll(filepath.Dir(j.Dir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := initDaemon(t.Context(), j.Dir); err != nil {
		t.Fatal(err)
	}
	d, err := serveDaemon(j.Dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	s := j.script()
	for range 5 {
		if err := d.client.run(s.Next()); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.stop(); err != nil {
		t.Fatal(err)
	}
	if r := verifyDaemon(t.Context(), j, 9); r.Outcome != OutcomeLost || r.At != 5 {
		t.Errorf("5 of 9 writes are there: %+v", r)
	}
	r := verifyDaemon(t.Context(), j, 5)
	if why, known := (RoundEvidence{}).notInside(j, r); r.Outcome != OutcomeOK || r.At != 5 || why != neverTrimmed || !known {
		t.Errorf("%+v is a sample: %q", r, why)
	}
	tornDaemon(t, j, 25)
	if err := os.RemoveAll(filepath.Join(daemonVolume(j.Dir), "workspaces")); err != nil {
		t.Fatal(err)
	}
	if r := verifyDaemon(t.Context(), j, 5); r.Outcome != OutcomeRefused || !strings.Contains(r.Error, "did not start") {
		t.Errorf("a damaged volume: %+v", r)
	}
}

// tornDaemon kills the daemon behind one more command, takes a few bytes off the last
// frame and verifies. No checkpoint holds that frame, as after a real cut; it only
// releases the file's handle, so the command stays. commands are in the volume already.
func tornDaemon(t *testing.T, j Job, commands int) {
	t.Helper()
	d, err := serveDaemon(j.Dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	s := j.script()
	for range commands {
		s.Next()
	}
	err = d.client.run(s.Next())
	d.kill()
	if err != nil {
		t.Fatal(err)
	}
	files, err := journalFiles(daemonVolume(j.Dir))
	if err != nil {
		t.Fatal(err)
	}
	size, err := journalSize(daemonVolume(j.Dir))
	if err == nil {
		err = os.Truncate(files[len(files)-1], size-5)
	}
	if err != nil {
		t.Fatal(err)
	}
	r := verifyDaemon(t.Context(), j, commands+1)
	if r.Outcome != OutcomeTorn || r.Tail == nil || r.Tail.At >= r.Tail.Size || r.At != commands+1 {
		t.Errorf("half a frame: %+v, %+v", r, r.Tail)
	}
}

// TestARefusedDaemonStartIsALoss: the volume refused a start after a kill, under the
// recorder. That it opens later does not help.
func TestARefusedDaemonStartIsALoss(t *testing.T) {
	useStandIn(t)
	r := only(PlanRound("rehearsal", t.TempDir(), 2, 0, Options{Daemon: true}), CaseDaemon, CaseControl)
	t.Setenv("HFS_POWERCUT_REFUSE", filepath.Join(t.TempDir(), "started"))
	e := rehearse(t, r, nil, cutAll)
	m := e.Acks.Missed["daemon"]
	if !e.held(r.Jobs[0]) || !strings.Contains(m.Error, "refused for the test") || len(e.Acks.Errors) > 0 {
		t.Errorf("%+v", e.Acks)
	}
	if v := verdictOf(t, JudgeCuts([]RoundEvidence{e}, Options{}), CaseDaemon); v.Verdict != Fail || !strings.Contains(strings.Join(v.Why, "\n"), "refused for the test") {
		t.Errorf("%+v", v)
	}
}

// TestWhatADaemonRoundSays: what the judge makes of the daemon's state at the cut, of a
// start that half a frame refused, and of a daemon that died by itself.
func TestWhatADaemonRoundSays(t *testing.T) {
	starts := []int{1, 3, 5, 7, 9, 11} // the rounds of daemon.starts, from 0
	ready := func(e []RoundEvidence, rounds ...int) {
		for _, i := range rounds {
			e[i].Acks.Daemon["daemon"] = stateReady
		}
	}
	for name, x := range map[string]struct {
		change    func(e []RoundEvidence)
		want, why string
	}{
		"two in a start": {func(e []RoundEvidence) { ready(e, starts[2:]...) }, Pass, "2 cuts fell into a start"},
		"one in a start": {func(e []RoundEvidence) { ready(e, starts[1:]...) }, Inconclusive, "1 cuts fell into a start"},
		"no word of it":  {func(e []RoundEvidence) { e[3].Acks.Daemon = nil }, Inconclusive, "round 4 does not say whether daemon was in a start"},
		"half a frame": {func(e []RoundEvidence) {
			for _, i := range starts[:3] {
				e[i].Acks.Missed = map[string]Miss{"daemon": {Torn: true, Error: "half a frame"}}
			}
		}, Inconclusive, "round 2 daemon is no sample: the daemon did not run at the cut: half a frame"},
		"died before the request": {func(e []RoundEvidence) {
			e[4] = RoundEvidence{Round: e[4].Round, Acks: &Acks{Ended: "an error", Errors: []string{"E plain x", "E daemon " + behindPoint + ": command 9: EOF"}}}
		}, Fail, "round 5 daemon: the daemon failed while the machine ran: command 9: EOF"},
		"an error before its point": {func(e []RoundEvidence) {
			e[4].Acks.Ended, e[4].Acks.Errors = "an error", []string{"E daemon command 9: EOF"}
		}, Fail, "round 5 daemon: the daemon failed while the machine ran: command 9: EOF"},
		"a first start that failed": {func(e []RoundEvidence) {
			e[4].Acks.Ended, e[4].Acks.Errors = "an error", []string{"E daemon the daemon did not start: exit status 1"}
		}, Inconclusive, "round 5 daemon: the daemon or its set-up failed: the daemon did not start"},
		"no cut in time": {func(e []RoundEvidence) {
			e[4].Acks.Ended, e[4].Acks.Errors = "an error", []string{"E daemon no cut within 5000 commands"}
		}, Pass, "round 5 does not count"},
		"another job's error": {func(e []RoundEvidence) {
			e[4].Acks.Ended, e[4].Acks.Errors = "an error", []string{"E plain command 9: EOF"}
		}, Pass, "round 5 does not count"},
	} {
		e := madeUp(12, Options{Daemon: true})
		x.change(e)
		vs := JudgeCuts(e, Options{})
		if v := verdictOf(t, vs, "all"); v.Verdict != x.want || !strings.Contains(said(vs), x.why) {
			t.Errorf("%s: %s", name, said(vs))
		}
	}
}

// TestRecorderKeepsEveryError: the daemon's error stands behind another job's in one batch.
func TestRecorderKeepsEveryError(t *testing.T) {
	r := only(PlanRound("rehearsal", "/x", 1, 0, Options{Daemon: true}), CaseDaemon, CaseWrite)
	a, err := Record(t.Context(), r, t.TempDir(), strings.NewReader("D daemon starts\nD daemon ready\nE plain x\nE daemon "+behindPoint+": y\n"), io.Discard, DefaultTimes())
	if err != nil {
		t.Fatal(err)
	}
	// The first two lines may come in a batch of their own; the errors too.
	if len(a.Errors) == 0 || a.Errors[0] != "E plain x" || a.Daemon["daemon"] != stateReady {
		t.Errorf("%+v", a)
	}
	ch := make(chan string, 1)
	ch <- "E daemon " + behindPoint + ": y"
	c := &recorder{round: r, acks: &Acks{}, log: discard{}}
	if errs := c.batch("E plain x", ch); len(errs) != 2 {
		t.Errorf("%v", errs)
	}
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }
func (discard) Sync() error                 { return nil }

// TestOnlyADeadSocketGoes: the socket of a daemon that answers stays.
func TestOnlyADeadSocketGoes(t *testing.T) {
	dir := shortDir(t)
	name := filepath.Join(dir, "control", "admin-x.sock")
	if err := os.Mkdir(filepath.Dir(name), 0o700); err != nil {
		t.Fatal(err)
	}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: name, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	l.SetUnlinkOnClose(false)
	if err := removeStaleSocket(dir); err == nil || !strings.Contains(err.Error(), "still answers") {
		t.Errorf("a live socket: %v", err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(name); err != nil {
		t.Fatal(err)
	}
	if err := removeStaleSocket(dir); err != nil {
		t.Error(err)
	}
	if _, err := os.Lstat(name); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the dead socket is still there: %v", err)
	}
}

// TestDaemonEndsWithItsWriter: no daemon outlives a round whose recorder is gone, whichever
// of the two pipes ends first. The other one stays open.
func TestDaemonEndsWithItsWriter(t *testing.T) {
	for _, first := range []string{"input", "output early", "output late"} {
		t.Run(first, func(t *testing.T) { endOfAPipe(t, first) })
	}
}

// TestGone: an open pipe that is read, idle or full is not gone; one without a reader is.
func TestGone(t *testing.T) {
	r, out, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = out.Close() }()
	if gone(out) || gone(io.Discard) {
		t.Error("gone with its reader there")
	}
	if err := out.SetWriteDeadline(time.Now().Add(100 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if _, err := out.Write(make([]byte, 4<<20)); err == nil {
		t.Fatal("the pipe takes 4 MiB")
	}
	if gone(out) {
		t.Error("gone because it is full")
	}
	_ = r.Close()
	if !gone(out) {
		t.Error("not gone without a reader")
	}
	file, err := os.Create(filepath.Join(t.TempDir(), "lines"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	if gone(file) {
		t.Error("a file is gone")
	}
}

func endOfAPipe(t *testing.T, first string) {
	useStandIn(t)
	r := only(PlanRound("rehearsal", t.TempDir(), 1, 0, Options{Daemon: true}), CaseDaemon)
	if err := Init(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	plan := filepath.Join(t.TempDir(), "round.json")
	if err := WriteJSON(plan, r); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), childEnv+"="+plan)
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
	defer func() { _ = in.Close() }()
	var kids []int
	for end := time.Now().Add(20 * time.Second); len(kids) == 0 && time.Now().Before(end); time.Sleep(time.Millisecond) {
		kids = children(cmd.Process.Pid)
	}
	switch first {
	case "output early":
		_ = out.Close() // the job still has a line to say: D daemon ready
	case "output late":
		// Nobody confirms a command, so this is the job's last line.
		last := fmt.Sprintf("A daemon %d", Window)
		lines := bufio.NewScanner(out)
		for lines.Scan() && lines.Text() != last {
		}
		if lines.Text() != last {
			t.Fatal("the writer ended before its last line")
		}
		time.Sleep(200 * time.Millisecond) // it waits for the recorder now
		_ = out.Close()
	default:
		_ = in.Close()
		go func() { _, _ = io.Copy(io.Discard, out) }()
	}
	over := time.AfterFunc(30*time.Second, func() {
		t.Error("the writer goes on")
		_ = cmd.Process.Kill()
	})
	_, _ = cmd.Process.Wait()
	over.Stop()
	if len(kids) == 0 {
		t.Fatal("the writer started no daemon")
	}
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if dead(kids[0]) {
			return
		}
		if time.Now().After(end) {
			t.Fatal("the daemon still runs")
		}
	}
}

// TestRealDaemonCutsATornTail: the plan and the cut of the real volume-repair-tail, and
// a real daemon that trims.
func TestRealDaemonCutsATornTail(t *testing.T) {
	if os.Getenv("HFS_POWERCUT_LOOP") != "1" {
		t.Skip("set HFS_POWERCUT_LOOP=1 (root: the daemon takes only reserved source ports)")
	}
	realDaemon(t)
	j := only(PlanRound("rehearsal", shortDir(t), 1, 0, Options{Daemon: true}), CaseDaemon).Jobs[0]
	if err := os.MkdirAll(filepath.Dir(j.Dir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := initDaemon(t.Context(), j.Dir); err != nil {
		t.Fatal(err)
	}
	tornDaemon(t, j, 0)
}
