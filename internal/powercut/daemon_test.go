package powercut

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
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

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/nfsbudget"
	"git.buetow.org/homelabfs/internal/nfsfront"
	"git.buetow.org/homelabfs/internal/nfsfront/nfsdev"
	"git.buetow.org/homelabfs/internal/storage"
)

// The tests of the daemon job run it with a stand-in: this test binary again, which knows
// the four commands that the job uses and serves a volume of nfsdev with small segments
// on 127.0.0.1. The real homelabfs refuses that address; it runs in TestLoopCutTrimmed.
const (
	programEnv = "HFS_POWERCUT_PROGRAM" // the homelabfs of a test, for its writer too
	listenEnv  = "HFS_POWERCUT_LISTEN"  // where the stand-in listens
	silentEnv  = "HFS_POWERCUT_SILENT"  // if set, the stand-in logs nothing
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
	if os.Getenv(silentEnv) != "" {
		log.SetOutput(io.Discard)
	}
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
		if !e.held(r.Jobs[0]) || x.Outcome != OutcomeOK || !x.Reused || x.Fallback != "" || x.Unmeasured != "" || x.At < x.Logged {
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

// newDaemon makes a volume that the stand-in serves.
func newDaemon(t *testing.T) Job {
	t.Helper()
	useStandIn(t)
	j := only(PlanRound("rehearsal", t.TempDir(), 1, 0, Options{Daemon: true}), CaseDaemon).Jobs[0]
	if err := os.MkdirAll(filepath.Dir(j.Dir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := initDaemon(t.Context(), j.Dir); err != nil {
		t.Fatal(err)
	}
	return j
}

// trimmedDaemon runs commands until the journal has lost its beginning, and stops.
func trimmedDaemon(t *testing.T) (j Job, commands int) {
	t.Helper()
	j = newDaemon(t)
	d, err := serveDaemon(j.Dir, nil)
	if err != nil {
		t.Fatal(err)
	}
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
	if err := d.stop(); err != nil {
		t.Fatal(err)
	}
	return j, commands
}

// judgedWith is the verdict on 12 good rounds, one of whose daemon volumes has the result r.
func judgedWith(t *testing.T, r Result) (Verdict, string) {
	t.Helper()
	e := madeUp(12, Options{Daemon: true})
	r.Logged, r.At = 500, 501 // what madeUp has acknowledged
	*result(e, 4, "daemon") = r
	vs := JudgeCuts(e, Options{})
	return verdictOf(t, vs, CaseDaemon), said(vs)
}

// TestDaemonSaysThatItReused: a trimmed volume that both starts reused, and the same one
// with a daemon that logs nothing. The lines of its earlier starts are still in the log.
func TestDaemonSaysThatItReused(t *testing.T) {
	j, n := trimmedDaemon(t)
	r := verifyDaemon(t.Context(), j, n)
	if r.Outcome != OutcomeOK || !r.Reused || r.Fallback != "" || r.Block != nil || r.Unmeasured != "" {
		t.Errorf("%+v", r)
	}
	if v, all := judgedWith(t, r); v.Verdict != Pass || !strings.Contains(all, "12 samples") {
		t.Error(all)
	}
	t.Setenv(silentEnv, "1")
	r = verifyDaemon(t.Context(), j, n+after) // the first one wrote on
	if r.Outcome != OutcomeOK || r.Reused || r.Fallback != "" || strings.Count(r.Unmeasured, silentStart+": 0 start lines") != 2 {
		t.Errorf("a silent daemon: %+v", r)
	}
	if v, all := judgedWith(t, r); v.Verdict != Inconclusive || !strings.Contains(all, "FINDING round 5 daemon: "+silentStart) || !strings.Contains(all, "11 samples") {
		t.Error(all)
	}
}

// TestDaemonSaysWhyItRefused: a volume with one flipped bit, which the daemon builds again.
// It names the same frame and block as a start in this process, and says no more of it.
func TestDaemonSaysWhyItRefused(t *testing.T) {
	held, n, _ := heldVolume(t, 202, 148)
	damaged, want := flipped(t, held, n)
	j := newDaemon(t)
	if err := os.Rename(daemonVolume(j.Dir), daemonVolume(j.Dir)+"-empty"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(damaged.Dir, daemonVolume(j.Dir)); err != nil {
		t.Fatal(err)
	}
	held.Name, held.Dir = j.Name, j.Dir // the script stays that of the volume
	j = held
	r := verifyDaemon(t.Context(), j, n)
	if r.Outcome != OutcomeOK || r.Reused || r.Fallback != want.Fallback || r.Unmeasured != neverTrimmed {
		t.Fatalf("%+v, want the reason %q", r, want.Fallback)
	}
	if b := r.Block; b == nil || b.Sequence != want.Block.Sequence || b.Block != want.Block.Block || b.Error != unseenBlock || b.harmless(0) || b.fault(0) {
		t.Errorf("%+v, want %+v", b, want.Block)
	}
	r.Unmeasured = "" // the reason alone
	if v, all := judgedWith(t, r); v.Verdict != Inconclusive || !strings.Contains(all, "FINDING round 5 daemon: "+want.Fallback) || !strings.Contains(all, unseenBlock) {
		t.Error(all)
	}
}

// flipped is a copy of a volume with one bit flipped, so that its start gives the words of
// the harmless rebuild, and what a start of such a copy finds.
func flipped(t *testing.T, j Job, n int) (Job, Result) {
	t.Helper()
	for _, p := range payloads(t, j.Dir) {
		raw, err := os.ReadFile(filepath.Join(j.Dir, p))
		if err != nil {
			t.Fatal(err)
		}
		for at := 0; at < len(raw); at += storage.BlockSize {
			bad := slices.Clone(raw)
			bad[at+min(storage.BlockSize, len(raw)-at)/2] ^= 1
			put := func() Job {
				x := copied(t, j)
				if err := os.WriteFile(filepath.Join(x.Dir, p), bad, 0o600); err != nil {
					t.Fatal(err)
				}
				return x
			}
			if r := verifyVolume(t.Context(), put(), n); r.Outcome == OutcomeOK && rewritten.MatchString(r.Fallback) {
				return put(), r
			}
		}
	}
	t.Fatal("no flipped block gave the words")
	return Job{}, Result{}
}

// TestATrimmedDaemonThatRefuses: it cannot build its store again, so it does not start. A
// refusal that it logs stands in both fields. One from before it looks at the store, for an
// index without a record, is not in the line: the start is unmeasured then, and as bad.
func TestATrimmedDaemonThatRefuses(t *testing.T) {
	j, n := trimmedDaemon(t)
	for name, x := range map[string]struct {
		file, fallback, unmeasured string
	}{
		"no marker":       {"journal/format.json", storage.ErrReuseRefused.Error() + ": format markers: ", ""},
		"no index record": {"data/index.db", "", silentStart + ": 0 start lines"},
	} {
		kept := filepath.Join(daemonVolume(j.Dir), "workspaces", keptWorkspace(daemonVolume(j.Dir)), x.file)
		raw, err := os.ReadFile(kept)
		if err == nil {
			err = os.Truncate(kept, 0)
		}
		if err != nil {
			t.Fatal(err)
		}
		r := verifyDaemon(t.Context(), j, n)
		if r.Outcome != OutcomeRefused || r.Reused || !strings.HasPrefix(r.Fallback, x.fallback) || (r.Fallback == "") != (x.fallback == "") ||
			!strings.Contains(r.Error, r.Fallback) || r.Unmeasured != x.unmeasured {
			t.Errorf("%s: %+v", name, r)
		}
		if v, all := judgedWith(t, r); v.Verdict != Fail {
			t.Errorf("%s: %s", name, all)
		}
		if err := os.WriteFile(kept, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// TestStartLine: only one whole line of the form that the daemon writes says something.
func TestStartLine(t *testing.T) {
	const at, reused = "2026/12/25 10:44:52 ", `fsservice: start: reuse reused=true refused="" fallbacks=0 redo_unverified=3 last_redo_unverified=1 records=[a b]`
	refused := strings.Replace(strings.Replace(reused, "true", "false", 1), `""`, `"a \"b\" c\nd"`, 1)
	for name, x := range map[string]struct {
		log  string
		want storeTaken
		err  string
	}{
		"reused":              {"other\n" + at + reused + "\n{}\n", storeTaken{reused: true, unverified: 3}, ""},
		"without a time":      {reused, storeTaken{reused: true, unverified: 3}, ""},
		"refused":             {at + refused + "\n", storeTaken{refused: "a \"b\" c\nd", unverified: 3}, ""},
		"nothing":             {"", storeTaken{}, "0 start lines"},
		"two":                 {at + reused + "\n" + at + refused + "\n", storeTaken{}, "2 start lines"},
		"half a line":         {at + reused[:len(reused)-5], storeTaken{}, "0 start lines"},
		"behind other words":  {"he said " + reused + "\n", storeTaken{}, "0 start lines"},
		"no such number":      {strings.Replace(reused, "=3", "=99999999999999999999", 1), storeTaken{}, "out of range"},
		"a new form":          {strings.Replace(reused, "fallbacks=0 ", "", 1), storeTaken{}, "0 start lines"},
		"reason that is none": {strings.Replace(reused, `""`, `"\q"`, 1), storeTaken{}, "its reason"},
	} {
		got, err := parseStart(x.log)
		if got != x.want || (err == nil) != (x.err == "") || err != nil && !strings.Contains(err.Error(), x.err) {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
}

// TestLogOfOneStart: the lines from before the start do not count, a log that is not
// there says nothing, and one without an end is not read to it.
func TestLogOfOneStart(t *testing.T) {
	dir := t.TempDir()
	if from, err := logEnd(dir); from != 0 || err != nil {
		t.Errorf("%d, %v", from, err)
	}
	if _, err := startSaid(dir, 0, nil); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("no log: %v", err)
	}
	file := filepath.Join(dir, "daemon.log")
	line := `fsservice: start: reuse reused=true refused="" fallbacks=0 redo_unverified=0 last_redo_unverified=0 records=[]` + "\n"
	if err := os.WriteFile(file, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	from, err := logEnd(dir)
	if err != nil {
		t.Fatal(err)
	}
	if s, err := startSaid(dir, from, nil); err == nil {
		t.Errorf("the start before spoke for this one: %+v", s)
	}
	if s, err := startSaid(dir, 0, nil); err != nil || !s.reused {
		t.Errorf("%+v, %v", s, err)
	}
	if _, err := startSaid(dir, 0, io.ErrUnexpectedEOF); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("no start of the log: %v", err)
	}
	if err := os.Truncate(file, 1<<40); err != nil { // a hole: it takes no room
		t.Fatal(err)
	}
	if _, err := startSaid(dir, 0, nil); err == nil || !strings.Contains(err.Error(), "more than") {
		t.Errorf("an endless log: %v", err)
	}
}

// TestWhatTheStartsSaidIsJudged: what the two starts said, in the judge's words. Every
// one but a store that both reused is told; none is better than the empty fields were.
func TestWhatTheStartsSaidIsJudged(t *testing.T) {
	block := storage.ErrReuseRefused.Error() + ": redo source sequence 7: " + storage.ErrIntegrity.Error() + ": block 3"
	good, silent := storeTaken{reused: true}, errors.New("0 start lines")
	for name, x := range map[string]struct {
		first, second       storeTaken
		firstErr, secondErr error
		want, why           string
	}{
		"both reused":          {good, good, nil, nil, Pass, "12 samples"},
		"merged blocks":        {storeTaken{reused: true, unverified: 2}, good, nil, nil, Pass, "round 5 daemon: 2 blocks accepted by the redo merge rule"},
		"a refused block":      {storeTaken{refused: block}, good, nil, nil, Inconclusive, "FINDING round 5 daemon: " + block + ": what stood in the block is not decided: " + unseenBlock},
		"another reason":       {storeTaken{refused: "x"}, good, nil, nil, Inconclusive, "FINDING round 5 daemon: x"},
		"no reason":            {storeTaken{}, good, nil, nil, Inconclusive, "FINDING round 5 daemon: " + notReused},
		"a refused second one": {good, storeTaken{refused: block}, nil, nil, Inconclusive, "FINDING round 5 daemon: after a clean stop: " + block},
		"a second one without": {good, storeTaken{}, nil, nil, Inconclusive, "after a clean stop: " + notReused},
		"a silent first one":   {storeTaken{}, good, silent, nil, Inconclusive, "FINDING round 5 daemon: " + silentStart},
		"a silent second one":  {good, storeTaken{}, nil, silent, Inconclusive, "FINDING round 5 daemon: after a clean stop: " + silentStart},
	} {
		r := Result{Job: "daemon", Outcome: OutcomeOK}
		r.took(x.first, x.firstErr)
		r.tookAgain(x.second, x.secondErr)
		if v, all := judgedWith(t, r); v.Verdict != x.want || !strings.Contains(all, x.why) {
			t.Errorf("%s: %s", name, all)
		}
	}
}

// tornDaemon kills the daemon behind one more command, takes a few bytes off the last
// frame and verifies. commands are in the volume already. Behind a create the daemon writes a
// frame for the file's handle, after its answer: this waits for it, and then the command has to
// stay. Behind a write comes none, so the bytes are those of its COMMIT, which no cut could
// take after the answer: the volume may stand before that command or behind it.
func tornDaemon(t *testing.T, j Job, commands int) Result {
	t.Helper()
	d, err := serveDaemon(j.Dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	s := j.script()
	for range commands {
		s.Next()
	}
	o, logged := s.Next(), commands
	err = d.client.run(o)
	if err == nil && o.Kind == "create" {
		logged++
		err = handleFrame(daemonVolume(j.Dir))
	}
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
	r := verifyDaemon(t.Context(), j, logged)
	if r.Outcome != OutcomeTorn || r.Tail == nil || r.Tail.At >= r.Tail.Size || r.At < logged || r.At > commands+1 || !r.Reused || r.Fallback != "" || strings.Contains(r.Unmeasured, silentStart) {
		t.Errorf("half a frame: %+v, %+v", r, r.Tail)
	}
	return r
}

// handleFrame waits until the last frame of a journal is that of a handle.
func handleFrame(dir string) error {
	for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(time.Millisecond) {
		files, err := journalFiles(dir)
		if err != nil {
			return err
		}
		raw, err := os.ReadFile(files[len(files)-1])
		if err != nil {
			return err
		}
		pinned := false
		wholeFrames(raw, func(r record.Record) { _, pinned = r.Payload.(record.HandlePin) })
		if pinned {
			return nil
		}
	}
	return errors.New("no frame of a handle came behind the create")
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
