package storagecrash

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/failpoint"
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
	if ch.c.Arm == armRestart || redoArm(ch.c.Arm) {
		ch.arm()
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
	ch.n = attach(t, spec.Volume, reg)
	ch.n.c.Segment.Failpoint = func(stage string) error {
		if ch.segmentOn.Load() && "segment."+stage == string(ch.c.Hook) && ch.segmentHits.Add(1) == ch.c.Nth {
			ch.kill()
		}
		return nil
	}
	ch.n.c.Segment.Recovery.Failpoint = ch.n.c.Segment.Failpoint
	return ch
}

// workload starts the volume, runs the script and, for armReplay, stops
// and starts it again.
func (ch *child) workload() {
	t, c := ch.t, ch.c
	if err := ch.n.start(1); err != nil {
		t.Fatal(err)
	}
	ops := c.script()
	target := armOp(c.Label, ops)
	if c.Arm == armHeld || c.Arm == armHeldTruncate {
		go ch.holdWorker(tears(ops))
	}
	if c.Arm == armLive && c.Label != "close" && c.Label != "tail" && target < 0 {
		ch.arm()
	}
	for i, o := range ops {
		if c.Prefix != "" {
			o.Name = c.Prefix + o.Name
			if o.To != "" {
				o.To = c.Prefix + o.To
			}
		}
		at := strconv.Itoa(i)
		if c.Arm == armRestartAfterClean && i == c.Ops-restartTail {
			if err := ch.n.stop(); err != nil {
				t.Fatal(err)
			}
			ch.arm()
			if err := ch.n.start(2); err != nil {
				t.Fatal(err)
			}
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
	}
	if c.Label == "close" {
		ch.arm() // the kill comes in the clean stop after this
	}
	if c.Arm == armReplay {
		if err := ch.n.stop(); err != nil {
			t.Fatal(err)
		}
		ch.arm()
		if err := ch.n.start(2); err != nil {
			t.Fatal(err)
		}
	}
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
	}
}

// holdWorker is the held arm: it blocks each hit of the held point in turn;
// while an op that tears is held, it waits a while for the committer to
// reach the case's point and kills there, else releases the hit.
func (ch *child) holdWorker(tear []bool) {
	held := failpoint.StoragePayloadWritten
	if ch.c.Arm == armHeldTruncate {
		held = failpoint.StorageTruncateCut
	}
	// Each commit waits at its first stage, before every point a held
	// case kills at, so a cut job is still on its way when an op is held.
	if _, err := ch.ctl.Enable(failpoint.StorageCommitFlushed, failpoint.Rule{Action: failpoint.Sleep, Duration: 50 * time.Millisecond}); err != nil {
		panic(err)
	}
	for {
		h, err := ch.ctl.Enable(held, failpoint.Rule{Action: failpoint.Block, Nth: 1})
		if err != nil {
			panic(err)
		}
		<-h.Triggered()
		if i := ch.op.Load(); ch.inFlight.Load() && i < int64(len(tear)) && tear[i] {
			p, err := ch.ctl.Enable(ch.c.Hook, failpoint.Rule{Action: failpoint.Block, Nth: 1})
			if err != nil {
				panic(err)
			}
			select {
			case <-p.Triggered():
				ch.kill() // the worker is still held
			case <-time.After(300 * time.Millisecond):
				if err = ch.ctl.Disable(ch.c.Hook); err != nil {
					panic(err)
				}
			}
		}
		h.Release()
	}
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
		go ch.killInTurn()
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
func (ch *child) killInTurn() {
	for hits := uint64(1); ; hits++ {
		a, err := ch.ctl.Enable(ch.c.Hook, failpoint.Rule{Action: failpoint.Block, Nth: 1})
		if err != nil {
			panic(err)
		}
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

// reports is what a child said on its pipe.
type reports struct {
	acked    map[int]bool
	inFlight int // -1 for none
	killed   bool
	done     bool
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
		}
	}
	return rep
}

// runChild runs one case in a child process and returns what it reported:
// the acknowledged commands, the one in flight and whether it was killed at
// the hook.
func runChild(t *testing.T, v volume, c crashCase) (reports, error) {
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
	rep := readReports(r)
	waitErr := cmd.Wait()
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
