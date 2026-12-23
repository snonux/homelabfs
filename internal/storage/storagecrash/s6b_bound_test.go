package storagecrash

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/index"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// S6b commit 8 (plan section 6): the measurements of a bounded reopen.

// oneByteFiles is the number of files the one-byte workload writes.
const oneByteFiles = 4

// oneByteScript is the "onebyte" workload: n one-byte writes, round robin
// over oneByteFiles files at rising offsets, after their creates.
func oneByteScript(n int) []op {
	ops := make([]op, 0, n+oneByteFiles)
	for f := range oneByteFiles {
		ops = append(ops, op{Kind: "create", Name: fmt.Sprintf("b%d", f)})
	}
	for i := range n {
		ops = append(ops, op{Kind: "write", Name: fmt.Sprintf("b%d", i%oneByteFiles), Off: int64(i / oneByteFiles), Data: []byte{byte('a' + i%26)}})
	}
	return ops
}

// redoBoundFrames is the R5 bound on the frames a redo may redo (ten
// intervals of 4,096 frames; S5 plan 9).
const redoBoundFrames = 40960

// counters counts hits of the redo's points on one start.
type counters map[failpoint.Name]*failpoint.Activation

var countedPoints = []failpoint.Name{
	failpoint.RecoverRedoWrite, failpoint.RecoverL0Pages, failpoint.RecoverL0Committed,
	failpoint.RecoverL0Reused, failpoint.RecoverJournalSynced, failpoint.RecoverTornMerged,
}

// counting returns a registry that counts countedPoints and, when cut is
// set, fails the start at hit cutNth of cut (a cut pass, like a kill).
func counting(t *testing.T, cut failpoint.Name, cutNth uint64) (*failpoint.Registry, counters) {
	t.Helper()
	reg, ctl := failpoint.NewForTesting()
	out := counters{}
	for _, p := range countedPoints {
		a, err := ctl.Enable(p, failpoint.Rule{Action: failpoint.ReturnError, Err: errCount, Nth: math.MaxUint64})
		if err != nil {
			t.Fatal(err)
		}
		out[p] = a
	}
	if cut != "" {
		a, err := ctl.Enable(cut, failpoint.Rule{Action: failpoint.ReturnError, Err: errCount, Nth: cutNth})
		if err != nil {
			t.Fatal(err)
		}
		out[cut] = a
	}
	return reg, out
}

func (c counters) n(p failpoint.Name) uint64 { return c[p].Hits() }

// redoHeaderCount reads the L0 entry count from the redo header of a
// volume whose pass 1 committed L0 ("" when there is no header).
func redoHeaderCount(t *testing.T, v volume) (uint64, bool) {
	t.Helper()
	var count uint64
	var ok bool
	editIndex(t, v, func(w index.Writer) error {
		h, found, err := w.Get(index.Redo, []byte("\x00header"))
		if err != nil || !found || len(h) < hdrCount+8 {
			return err
		}
		count, ok = binary.BigEndian.Uint64(h[hdrCount:]), true
		return nil
	})
	return count, ok
}

// noSyncFS drops the syncs of a journal root. A SIGKILL keeps the page
// cache, so the volume it leaves holds the same bytes with and without them;
// at one or more syncs per command they were most of the package's time on
// a disk (task ic5, batch review 6 N9). tmpfs, where a sync costs nothing,
// runs the committer against the worker in the same way.
type noSyncFS struct{ storage.Filesystem }

func (s noSyncFS) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	f, err := s.Filesystem.Open(ctx, name, flag, perm)
	if err != nil {
		return nil, err
	}
	return noSyncFile{f}, nil
}

func (noSyncFS) SyncDir(ctx context.Context, _ string) error { return ctx.Err() }

type noSyncFile struct{ vfs.File }

func (noSyncFile) Sync(ctx context.Context) error     { return ctx.Err() }
func (noSyncFile) DataSync(ctx context.Context) error { return ctx.Err() }

// killedOneByte runs n one-byte writes with Reuse and Trim on and the
// given commit interval, killed at the payload write of the last one; the
// child does not sync its journal (noSyncFS). With
// held above 0 the child is in lockstep and the commits are held for the
// last held writes, so the suffix is the same in every run; with 0 the
// committer runs free.
func killedOneByte(t *testing.T, n int, interval int64, held int) (volume, crashCase, reports) {
	t.Helper()
	v := format(t, t.TempDir())
	v.Reuse, v.Trim, v.Interval, v.LogicalBytes, v.Operations, v.Handles = true, true, interval, 1<<30, 1<<17, 1<<16
	c := crashCase{Hook: failpoint.StoragePayloadWritten, Nth: uint64(n), Arm: armLive, Ops: n, Reuse: true, Trim: true, Workload: "onebyte", NoJournalSync: true}
	if held > 0 {
		c.Lockstep, c.Hold = true, oneByteFiles+n-held
	}
	rep, err := crash(t, v, c)
	if err != nil || !rep.killed {
		t.Fatalf("n=%d: killed %v, %v", n, rep.killed, err)
	}
	return v, c, rep
}

// openCounted starts the volume with the registry; it returns the node
// or the start's error.
func openCounted(t *testing.T, v volume, reg *failpoint.Registry) (*node, error) {
	t.Helper()
	return startOn(t, v, nil, reg)
}

// judgeOpen checks that the open volume serves the acknowledged model.
func judgeOpen(t *testing.T, n *node, c crashCase, rep reports) {
	t.Helper()
	ops := c.script()
	model, _, err := ackedModel(ops, rep)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = judge(c, n, ops, rep.inFlight, model); err != nil {
		t.Fatal(err)
	}
}

// boundRound is one history size's measurement.
type boundRound struct {
	n                                  int
	l0Entries, l0Syncs, redone, frames uint64
	synced, files                      int
	pass1, pass2                       time.Duration
}

// measureBound kills a run of n one-byte writes at its last payload
// write, then starts twice: pass 1 is cut right after its L0 commit (the
// header and entries durable), pass 2 opens. It returns the counters.
func measureBound(t *testing.T, n int) boundRound {
	t.Helper()
	// The committer runs free: a backlog that grew with N would show.
	v, c, rep := killedOneByte(t, n, tailInterval, 0)
	r := boundRound{n: n, files: len(journalFiles(t, v))}
	reg, cnt := counting(t, failpoint.RecoverL0Reread, 1)
	began := time.Now()
	if _, err := openCounted(t, v, reg); err == nil {
		t.Fatalf("n=%d: pass 1 was not cut after its L0 commit", n)
	}
	r.pass1 = time.Since(began)
	count, ok := redoHeaderCount(t, v)
	if !ok {
		t.Fatalf("n=%d: pass 1 left no redo header", n)
	}
	r.l0Entries, r.l0Syncs = count, cnt.n(failpoint.RecoverL0Committed)
	if p := cnt.n(failpoint.RecoverL0Pages); p != 1 || r.l0Syncs != 1 {
		t.Fatalf("n=%d: pass 1 wrote L0 in %d transactions, %d commits; want exactly one", n, p, r.l0Syncs)
	}
	reg, cnt = counting(t, "", 0)
	began = time.Now()
	node, err := openCounted(t, v, reg)
	if err != nil {
		t.Fatalf("n=%d: pass 2 did not open: %v", n, err)
	}
	defer node.close()
	r.pass2 = time.Since(began)
	if cnt.n(failpoint.RecoverL0Committed) != 0 || cnt.n(failpoint.RecoverL0Reused) != 1 || cnt.n(failpoint.RecoverJournalSynced) != 1 {
		t.Fatalf("n=%d: pass 2 committed L0 %d times, reused it %d times, ran J0 %d times", n, cnt.n(failpoint.RecoverL0Committed), cnt.n(failpoint.RecoverL0Reused), cnt.n(failpoint.RecoverJournalSynced))
	}
	r.redone = cnt.n(failpoint.RecoverRedoWrite)
	tr := node.service.Trim()
	r.synced = tr.Synced
	r.frames = storage.MarkSequence(node.service.Status().Catalog.Through) - storage.MarkSequence(tr.Anchor)
	judgeOpen(t, node, c, rep)
	return r
}

// TestRestartBoundedByHistory (S6b plan section 6, item 1; S5 plan 9;
// extends TestTrimBoundsJournalAndRestart): N one-byte writes with Reuse
// and Trim on, killed at storage.payload-written, then a pass cut after
// its L0 commit and a pass that opens. The work of the reopen does not
// grow with N: frames redone and read stay under the R5 bound, the
// counters at the larger N are at most twice those at the smaller plus a
// constant, L0 holds at most |X| entries (the files written), pass 1
// writes L0 in exactly one synced transaction, and J0 syncs at least one
// and at most the retained segments. Wall time is reported, not asserted.
// Under -race the large N is 16,000; with -short, 500 and 4,000.
//
// It is the package's longest test and uses about one CPU, so it runs
// beside TestCrashCoverage, TestCrashSeeds and
// TestTrimBoundsJournalAndRestart, whose verdicts do not depend on speed
// either (task ic5, batch review 6 N9).
func TestRestartBoundedByHistory(t *testing.T) {
	t.Parallel()
	sizes := []int{4000, 64000}
	switch {
	case testing.Short():
		sizes = []int{500, 4000}
	case raceDetector:
		sizes = []int{4000, 16000}
	}
	var rounds []boundRound
	for _, n := range sizes {
		r := measureBound(t, n)
		t.Logf("N=%6d: L0 %d entries in %d sync, redone %d frames, %d frames read, J0 synced %d of %d segment files, pass 1 %v, pass 2 %v",
			r.n, r.l0Entries, r.l0Syncs, r.redone, r.frames, r.synced, r.files, r.pass1.Round(time.Millisecond), r.pass2.Round(time.Millisecond))
		if r.l0Entries == 0 || r.l0Entries > oneByteFiles {
			t.Fatalf("N=%d: %d L0 entries, want 1 to |X| = %d", n, r.l0Entries, oneByteFiles)
		}
		if r.redone == 0 || r.redone > redoBoundFrames || r.frames > redoBoundFrames || r.redone > r.frames {
			t.Fatalf("N=%d: redone %d, read %d frames; bound %d", n, r.redone, r.frames, redoBoundFrames)
		}
		if r.synced < 1 || r.synced > r.files {
			t.Fatalf("N=%d: J0 synced %d of %d segment files", n, r.synced, r.files)
		}
		rounds = append(rounds, r)
	}
	small, large := rounds[0], rounds[1]
	const slack = 64
	if large.redone > 2*small.redone+slack || large.frames > 2*small.frames+slack || large.synced > 2*small.synced+2 {
		// L0 is bounded by |X| above, for every N: how many of the files
		// the last commit left in the suffix is the committer's timing.
		t.Fatalf("the reopen grew with the history: N=%d %+v, N=%d %+v", small.n, small, large.n, large)
	}
}

// TestRepeatedRedoBounded (S6b plan section 6, item 2): the redo cut k
// = 1, 2 and 5 times (each pass at a later redone frame), then a pass
// that opens. Every pass redoes the same suffix: its frames redone stay
// within a constant of the open pass's; the header and L0 are written
// once, by pass 1, and every later pass reuses them; the open volume
// serves the model.
func TestRepeatedRedoBounded(t *testing.T) {
	const n = 600
	var opens []uint64
	for _, k := range []int{1, 2, 5} {
		t.Run(fmt.Sprintf("k=%d", k), func(t *testing.T) {
			v, c, rep := killedOneByte(t, n, 8*tailInterval, 10)
			var passes []uint64
			committed, reused := uint64(0), uint64(0)
			for pass := range k {
				reg, cnt := counting(t, failpoint.ApplyAfterApply, uint64(pass+1))
				if _, err := openCounted(t, v, reg); err == nil {
					t.Fatalf("pass %d was not cut", pass+1)
				}
				passes = append(passes, cnt.n(failpoint.RecoverRedoWrite))
				committed += cnt.n(failpoint.RecoverL0Committed)
				reused += cnt.n(failpoint.RecoverL0Reused)
			}
			reg, cnt := counting(t, "", 0)
			node, err := openCounted(t, v, reg)
			if err != nil {
				t.Fatalf("after %d cut passes: %v", k, err)
			}
			defer node.close()
			open := cnt.n(failpoint.RecoverRedoWrite)
			committed += cnt.n(failpoint.RecoverL0Committed)
			reused += cnt.n(failpoint.RecoverL0Reused)
			t.Logf("k=%d: frames redone per cut pass %v, open pass %d; L0 committed %d, reused %d", k, passes, open, committed, reused)
			if open == 0 || open > redoBoundFrames {
				t.Fatalf("open pass redid %d frames", open)
			}
			for i, p := range passes {
				if p > open {
					t.Fatalf("cut pass %d redid %d frames, more than the open pass's %d", i+1, p, open)
				}
			}
			if committed != 1 || reused != uint64(k) {
				t.Fatalf("L0 committed %d times and reused %d times over %d passes; want 1 and %d", committed, reused, k+1, k)
			}
			judgeOpen(t, node, c, rep)
			opens = append(opens, open)
		})
	}
	for _, o := range opens[1:] {
		if o > 2*opens[0]+64 || opens[0] > 2*o+64 {
			t.Fatalf("open passes redid %v frames: not within a constant", opens)
		}
	}
}

// errCount is the error of a counting or cutting rule.
var errCount = errors.New("power cut")
