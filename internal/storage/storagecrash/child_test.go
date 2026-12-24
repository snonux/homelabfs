package storagecrash

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/apply"
	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/storage"
)

const childEnv = "HFS_STORAGECRASH_CHILD"

type childSpec struct {
	Volume volume
	Case   crashCase
}

// child is the state of the child process: its node, its failpoints and
// the report pipe to the parent.
type child struct {
	t    *testing.T
	c    crashCase
	n    *node
	ctl  *failpoint.Control
	mu   sync.Mutex
	pipe *os.File
	// inFlight is true between a mutating command's "S" and its "A".
	inFlight atomic.Bool
	armed    bool
	// op is the index of the op whose mutating command is in flight.
	op          atomic.Int64
	segmentOn   atomic.Bool
	segmentHits atomic.Uint64
	// hold is a SlowCommit case's held commit (holdCommit).
	hold *failpoint.Activation
	// step is a Lockstep case's pace; nil without it.
	step *lockstep
	// frames counts the redo's applies of a case with AtFrame.
	frames uint64
}

// lockstep makes a child's commits a function of its script alone (task
// db5). The worker starts each apply, and the client each command, only
// when no commit is pending (and, for the client, the last floor's trim is
// done), so every cut, record and floor falls at the same command on any
// disk or CPU. The trim matters too: a Reclaim cites only the releases above
// the journal's start, so its size depends on whether the trim ran, and the
// service's steps count bytes (task ub5). So no lockstep case has a command
// beside a trim; the cases with a free committer have. From the first frame of op Hold on, commits are held at
// commit-flushed: the kept record stays the last one before that frame,
// and every frame from it on is in the suffix.
type lockstep struct {
	ctl           *failpoint.Control
	cuts, dropped *failpoint.Activation
	// held stops the waits: a commit is held from here to the kill. Set by
	// the worker (Hold) or by the client between two commands (held arm).
	held bool
	// limit bounds each wait.
	limit time.Duration
}

// lockstepWait bounds a wait for the committer: a stuck one fails the
// child, never the assertion of a case.
const lockstepWait = 2 * time.Minute

func newLockstep(ctl *failpoint.Control) (*lockstep, error) {
	l := &lockstep{ctl: ctl, limit: lockstepWait}
	for _, p := range []struct {
		name failpoint.Name
		to   **failpoint.Activation
	}{{failpoint.StorageCut, &l.cuts}, {failpoint.StorageLayerDropped, &l.dropped}} {
		// A rule that never fires, to count the hits.
		a, err := ctl.Enable(p.name, failpoint.Rule{Action: failpoint.Block, Nth: math.MaxUint64})
		if err != nil {
			return nil, err
		}
		*p.to = a
	}
	return l, nil
}

// until returns once ready does, or an error that names what it waited for.
func (l *lockstep) until(what string, ready func() bool) error {
	for began := time.Now(); !ready(); time.Sleep(50 * time.Microsecond) {
		if time.Since(began) > l.limit {
			return fmt.Errorf("lockstep: %s did not end in %v", what, l.limit)
		}
	}
	return nil
}

// idle reports that every cut layer is committed and dropped.
func (l *lockstep) idle() bool { return l.dropped.Hits() == l.cuts.Hits() }

// beforeApply runs on the worker right before each apply.
func (ch *child) beforeApply() {
	l := ch.step
	if l == nil || l.held {
		return
	}
	if err := l.until("a commit before an apply", l.idle); err != nil {
		panic(err)
	}
	if ch.c.Hold == 0 || !ch.inFlight.Load() || ch.op.Load() < int64(ch.c.Hold) {
		return
	}
	l.held = true
	if _, err := l.ctl.Enable(failpoint.StorageCommitFlushed, failpoint.Rule{Action: failpoint.Block}); err != nil {
		panic(err)
	}
	// With a commit held, the worker would wait for ever at the hard
	// limit, or in a reclaim (it needs the commit of the object's writes):
	// the case's Hold is too far before its kill.
	time.AfterFunc(lockstepWait, func() {
		panic(fmt.Sprintf("lockstep: no kill by op %d with commits held since op %d", ch.op.Load(), ch.c.Hold))
	})
	full, err := l.ctl.Enable(failpoint.StorageHardLimitWait, failpoint.Rule{Action: failpoint.Block, Nth: 1})
	if err != nil {
		panic(err)
	}
	go func() {
		<-full.Triggered()
		panic(fmt.Sprintf("lockstep: the hard limit is reached at op %d with commits held since op %d", ch.op.Load(), ch.c.Hold))
	}()
}

// settled runs on the client before each command and after each op of the
// script.
func (ch *child) settled() {
	l := ch.step
	if l == nil || l.held {
		return
	}
	if err := quiet(ch.n); err != nil {
		panic(err)
	}
}

// report writes one line to the parent and tracks the command in flight.
func (ch *child) report(line string) {
	ch.mu.Lock()
	defer ch.mu.Unlock()
	switch {
	case strings.HasPrefix(line, "S "):
		ch.inFlight.Store(true)
	case strings.HasPrefix(line, "A "):
		ch.inFlight.Store(false)
	}
	if _, err := ch.pipe.WriteString(line + "\n"); err != nil {
		panic(err)
	}
}

func (ch *child) kill() {
	ch.report("K")
	_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
	select {}
}

// TestCrashChild is the child process. It does nothing in a normal run.
func TestCrashChild(t *testing.T) {
	raw := os.Getenv(childEnv)
	if raw == "" {
		t.Skip("crash child: run only by the harness")
	}
	var spec childSpec
	if err := json.Unmarshal([]byte(raw), &spec); err != nil {
		t.Fatal(err)
	}
	ch := newChild(t, spec)
	if ch.c.Arm == armRestart || ch.c.Arm == armLeftover || redoArm(ch.c.Arm) {
		if ch.c.AtFrame == 0 {
			ch.arm()
		}
		if err := ch.n.start(latestWorkspace(spec.Volume.Base) + 1); err != nil {
			t.Fatal(err)
		}
		if ch.c.Serve {
			ch.serve()
		}
	} else {
		ch.workload()
	}
	if ch.c.SlowCommit {
		// Not reached: let the held commit go, so the close can commit.
		_ = ch.ctl.Disable(failpoint.StorageCommitMeta)
	}
	ch.report("D")
	ch.n.close()
}

// newChild attaches the volume with a test registry. The segment writer's
// own stages (4.1 rotation row) are not failpoint names: they come through
// segment.Options.Failpoint, and recovery's stages (the removal of an
// abandoned segment in the start's first Recover) through the same seam.
func newChild(t *testing.T, spec childSpec) *child {
	reg, ctl := failpoint.NewForTesting()
	ch := &child{t: t, c: spec.Case, ctl: ctl, pipe: os.NewFile(3, "report")}
	if ch.c.S6a {
		if _, err := ctl.Enable(failpoint.StorageGuardSkip, failpoint.Rule{Action: failpoint.ReturnError, Err: errors.New("S6a binary: no guard")}); err != nil {
			t.Fatal(err)
		}
	}
	if d := ch.c.SlowWorker; d > 0 {
		if _, err := ctl.Enable(failpoint.ApplyBeforeApply, failpoint.Rule{Action: failpoint.Sleep, Duration: d}); err != nil {
			t.Fatal(err)
		}
	}
	if ch.c.Interval != 0 {
		spec.Volume.Interval = ch.c.Interval
	}
	ch.n = attach(t, spec.Volume, reg)
	if ch.c.NoJournalSync {
		ch.n.c.Source = noSyncFS{ch.n.c.Source}
	}
	if ch.c.AtFrame != 0 {
		hook := ch.n.c.Apply.Hook
		ch.n.c.Apply.Hook = func(ctx context.Context, b apply.Boundary) error {
			if b == apply.BeforeApply {
				ch.armAtFrame()
			}
			return hook(ctx, b)
		}
	}
	if ch.c.Lockstep {
		var err error
		if ch.step, err = newLockstep(ctl); err != nil {
			t.Fatal(err)
		}
		ch.n.step = ch.step
		ch.n.settle = func() error { ch.settled(); return nil }
		hook := ch.n.c.Apply.Hook
		ch.n.c.Apply.Hook = func(ctx context.Context, b apply.Boundary) error {
			if b == apply.BeforeApply {
				ch.beforeApply()
			}
			return hook(ctx, b)
		}
	}
	ch.n.c.Segment.Failpoint = func(stage string) error {
		if ch.segmentOn.Load() && "segment."+stage == string(ch.c.Hook) && ch.segmentHits.Add(1) == ch.c.Nth {
			ch.kill()
		}
		return nil
	}
	ch.n.c.Segment.Recovery.Failpoint = ch.n.c.Segment.Failpoint
	if ch.c.CutFrame != "" {
		ch.cutFrame()
	}
	ch.n.c.Source = watchedSource{ch.n.c.Source, ch.report}
	return ch
}

// workload starts the volume, runs the script and, for armReplay, stops
// and starts it again.
func (ch *child) workload() {
	t, c := ch.t, ch.c
	if c.Arm == armFirst {
		ch.arm()
	}
	if err := ch.n.start(1); err != nil {
		t.Fatal(err)
	}
	ops := c.script()
	target := armOp(c.Label, ops)
	tear := tears(ops)
	if c.Arm == armLive && c.Label != "close" && c.Label != "tail" && target < 0 {
		ch.arm()
	}
	for i, o := range ops {
		o = o.prefixed(c.Prefix)
		at := strconv.Itoa(i)
		if c.Arm == armRestartAfterClean && i == c.Ops-restartTail {
			ch.restart()
		}
		if c.Arm == armHeld && tear[i] && o.Kind == "write" || c.Arm == armHeldTruncate && tear[i] && o.Kind == "truncate" {
			ch.holdWorker()
		}
		err := ch.n.run(o, func(s string) {
			if s == "S" {
				ch.op.Store(int64(i))
			}
			if s == "S" && c.Arm == armLive && i == target {
				ch.arm() // a label naming an op (armOp): at its mutating command
			}
			ch.report(s + " " + at)
		}, func() {
			// Label "tail" arms before the release of the reap
			// workload's last op (reapTail).
			if c.Arm == armReap || c.Label == "tail" && i == len(ops)-1 {
				ch.arm()
			}
		})
		if err != nil {
			t.Fatalf("op %d (%v): %v", i, o, err)
		}
		ch.settled()
	}
	if c.Label == "close" {
		ch.arm() // the kill comes in the clean stop after this
	}
	if c.Arm == armReplay {
		ch.restart()
	}
}

// restart stops the volume cleanly, enables the kill and starts it again.
func (ch *child) restart() {
	if err := ch.n.stop(); err != nil {
		ch.t.Fatal(err)
	}
	ch.arm()
	if err := ch.n.start(2); err != nil {
		ch.t.Fatal(err)
	}
}

// prefixed is the op with prefix before its file names.
func (o op) prefixed(prefix string) op {
	o.Name = prefix + o.Name
	if o.To != "" {
		o.To = prefix + o.To
	}
	return o
}

// serve is a Serve case's second child after its redo committed P+1: it
// runs the rest of the script, from the command after the entry's
// in-flight one (whose durable frame the redo applied).
func (ch *child) serve() {
	ops := ch.c.script()
	for i := ch.c.From; i < len(ops); i++ {
		if err := ch.n.run(ops[i], func(s string) { ch.report(s + " " + strconv.Itoa(i)) }, func() {}); err != nil {
			ch.t.Fatalf("op %d (%v) after the redo: %v", i, ops[i], err)
		}
		ch.settled()
	}
}

// holdWorker is the held arm, called right before the first op whose redo
// must mismatch once a record names a floor. A held case is in lockstep,
// so no commit is pending. The op's open is an apply and cuts (at
// intervalBytes every apply does): that commit is held at its first stage.
// When the op's own apply is held between its payload change and its sums,
// the commit is let go to the case's point, and the kill comes there with
// the worker still held.
func (ch *child) holdWorker() {
	if ch.step.held || storage.MarkSequence(ch.n.service.Status().Catalog.Floor) == 0 {
		return
	}
	held := failpoint.StoragePayloadWritten
	if ch.c.Arm == armHeldTruncate {
		held = failpoint.StorageTruncateCut
	}
	block := func(p failpoint.Name) *failpoint.Activation {
		a, err := ch.ctl.Enable(p, failpoint.Rule{Action: failpoint.Block, Nth: 1})
		if err != nil {
			panic(err)
		}
		return a
	}
	ch.step.held = true
	commit, worker, point := block(failpoint.StorageCommitFlushed), block(held), block(ch.c.Hook)
	time.AfterFunc(lockstepWait, func() { panic("held: the worker or its commit did not get to its point") })
	go func() {
		<-commit.Triggered()
		<-worker.Triggered()
		commit.Release()
		<-point.Triggered()
		ch.kill()
	}()
}

// arm enables the kill at the case's hook once.
func (ch *child) arm() {
	if ch.armed {
		return
	}
	ch.armed = true
	if ch.c.SlowCommit {
		ch.holdCommit() // after the start, which commits
	}
	switch {
	case strings.HasPrefix(string(ch.c.Hook), "segment."):
		ch.segmentOn.Store(true)
	case ch.c.InFlight || ch.c.SlowCommit:
		// Enabled here and not in the goroutine: the worker must not pass
		// the hook with the commit held and no kill to come (task 4c5).
		go ch.killInTurn(ch.blockHook())
	case ch.c.Label == "after-accept":
		// A2, A3: kill at the hook's first hit after the redo accepted a
		// torn block (recover.torn-merged), before its record commits.
		merged, err := ch.ctl.Enable(failpoint.RecoverTornMerged, failpoint.Rule{Action: failpoint.Block, Nth: 1})
		if err != nil {
			ch.t.Fatal(err)
		}
		go func() {
			<-merged.Triggered()
			a, err := ch.ctl.Enable(ch.c.Hook, failpoint.Rule{Action: failpoint.Block, Nth: 1})
			if err != nil {
				panic(err)
			}
			merged.Release()
			<-a.Triggered()
			ch.kill()
		}()
	case ch.c.Label == "last" && ch.c.Hook == failpoint.RecoverRedoWrite:
		// After the last redo op nothing changes on disk before the redo
		// commit's cut, the first cut of a reuse: kill there (S6b).
		a, err := ch.ctl.Enable(failpoint.StorageCut, failpoint.Rule{Action: failpoint.Block, Nth: 1})
		if err != nil {
			ch.t.Fatal(err)
		}
		go func() {
			<-a.Triggered()
			ch.kill()
		}()
	default:
		a, err := ch.ctl.Enable(ch.c.Hook, failpoint.Rule{Action: failpoint.Block, Nth: ch.c.Nth})
		if err != nil {
			ch.t.Fatal(err)
		}
		go func() {
			<-a.Triggered()
			ch.kill()
		}()
	}
}

// holdCommit holds the next commit at commit-meta until it is called
// again, which lets the held one go (Enable releases the activation it
// replaces). A SlowCommit case's worker then reaches the hard limit with
// that commit pending however slow it is: a timed sleep at commit-pages
// let the commit finish first on a loaded host (task l65). commit-meta is
// after the index transaction, so the worker's own index writes (a
// reclaim's) do not wait for the held commit.
func (ch *child) holdCommit() {
	a, err := ch.ctl.Enable(failpoint.StorageCommitMeta, failpoint.Rule{Action: failpoint.Block, Nth: 1})
	if err != nil {
		panic(err)
	}
	ch.hold = a
}

// killInTurn blocks every hit of the hook in turn and kills at the first
// one reached while a mutating command is sent and not acknowledged
// (InFlight), or else at the Nth; re-enabling releases a hit it passes.
// With SlowCommit such a hit waits for the pending commit, which is the
// held one: it is let go (once it is held) and the next commit held,
// before the hit is released.
// a is the first hit's activation.
func (ch *child) killInTurn(a *failpoint.Activation) {
	time.Sleep(ch.c.ArmDelay)
	for hits := uint64(1); ; hits, a = hits+1, ch.blockHook() {
		<-a.Triggered()
		if ch.c.InFlight && ch.inFlight.Load() || !ch.c.InFlight && hits == ch.c.Nth {
			ch.kill()
		}
		if ch.c.SlowCommit {
			<-ch.hold.Triggered()
			ch.holdCommit()
		}
	}
}

// blockHook blocks the next hit of the case's hook.
func (ch *child) blockHook() *failpoint.Activation {
	a, err := ch.ctl.Enable(ch.c.Hook, failpoint.Rule{Action: failpoint.Block, Nth: 1})
	if err != nil {
		panic(err)
	}
	return a
}

// reports is what a child said on its pipe.
type reports struct {
	acked    map[int]bool
	inFlight int // -1 for none
	killed   bool
	done     bool
	// writing is the journal write that had not returned, nil for none.
	writing *journalWrite
	// output is the tail of a child's output when it finished without
	// reaching its point, for the not-reached verdict.
	output string
}

func readReports(r io.Reader) reports {
	rep := reports{acked: map[int]bool{}, inFlight: -1}
	scan := bufio.NewScanner(r)
	for scan.Scan() {
		f := strings.Fields(scan.Text())
		switch f[0] {
		case "K":
			rep.killed = true
		case "D":
			rep.done = true
		case "S":
			rep.inFlight, _ = strconv.Atoi(f[1])
		case "A":
			i, _ := strconv.Atoi(f[1])
			rep.acked[i], rep.inFlight = true, -1
		case "W":
			rep.writing = &journalWrite{name: f[1]}
			rep.writing.off, _ = strconv.ParseInt(f[2], 10, 64)
			rep.writing.length, _ = strconv.ParseInt(f[3], 10, 64)
		case "w":
			rep.writing = nil
		}
	}
	return rep
}

// runChild runs one case in a child process and returns what it reported:
// the acknowledged commands, the one in flight and whether it was killed at
// the hook. A child that hangs is stopped and fails (childSilence).
func runChild(t *testing.T, v volume, c crashCase) (reports, error) {
	return runChildWithin(t, v, c, childSilence)
}

func runChildWithin(t *testing.T, v volume, c crashCase, silence time.Duration) (reports, error) {
	raw, err := json.Marshal(childSpec{Volume: v, Case: c})
	if err != nil {
		return reports{}, err
	}
	r, w, err := os.Pipe()
	if err != nil {
		return reports{}, err
	}
	defer func() { _ = r.Close() }()
	cmd := exec.Command(os.Args[0], "-test.run=^TestCrashChild$", "-test.count=1")
	cmd.Env = append(os.Environ(), childEnv+"="+string(raw))
	cmd.ExtraFiles = []*os.File{w}
	var out strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &out
	err = cmd.Start()
	_ = w.Close()
	if err != nil {
		return reports{}, err
	}
	dog := watch(r, cmd.Process, silence)
	rep := readReports(dog)
	waitErr := cmd.Wait()
	if err = dog.verdict(c, rep.inFlight, out.String()); err != nil {
		return reports{}, err
	}
	var exit *exec.ExitError
	switch {
	case rep.killed:
		if !errors.As(waitErr, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
			return reports{}, fmt.Errorf("child reached the hook but did not die by SIGKILL: %v\n%s", waitErr, out.String())
		}
	case rep.done && waitErr == nil:
		rep.output = lastBytes(out.String(), 4096)
	default:
		return reports{}, fmt.Errorf("child failed: %v\n%s", waitErr, out.String())
	}
	return rep, nil
}

// lastBytes is the last n bytes of s.
func lastBytes(s string, n int) string {
	if len(s) > n {
		return "..." + s[len(s)-n:]
	}
	return s
}
