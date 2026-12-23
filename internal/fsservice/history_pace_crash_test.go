package fsservice

import (
	"bytes"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"os"
	"os/exec"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/apply"
	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/vfs"
)

// TestSlowCommitterNeverFillsHistory: with every commit slower than all the
// commands a limit takes, the step's wait keeps the history bounded. Without
// it the commands outrun the committer into NO_SPACE. The sleep is after the
// commit's index transaction: inside it, a write would wait anyway to put
// its checksums, and the test would show nothing.
func TestSlowCommitterNeverFillsHistory(t *testing.T) {
	f := setup(t, "sim")
	trimOn(&f.c)
	f.c.Apply.MaxFrames = 256
	reg, ctl := failpoint.NewForTesting()
	f.c.Storage.Failpoints = reg
	f.start()
	l := &historyLoad{f: f, name: "slow commits"}
	l.open()
	if _, err := ctl.Enable(failpoint.StorageCommitReread, failpoint.Rule{Action: failpoint.Sleep, Duration: 100 * time.Millisecond}); err != nil {
		t.Fatal(err)
	}
	for l.i < 600 {
		l.write()
	}
	l.trimmed()
}

const (
	paceChildEnv = "HFS_UB5_CHILD"
	paceRunNames = 1000 // the numbers one killed run may name files with
)

type paceChild struct {
	Paths     []string
	Selection apply.Selection
	Run       uint64
	Hook      failpoint.Name
	Nth       uint64
	Large     bool // largeVolume and largeWrite, not paceVolume and churn
}

var paceHooks = []failpoint.Name{
	failpoint.StorageApplyMerged, failpoint.StorageCut, failpoint.StorageCommitPages, failpoint.StorageCommitMeta,
	failpoint.StorageCommitReread, failpoint.StorageCommitFloorChosen,
	failpoint.StorageTrimBeforeUnlink, failpoint.StorageTrimUnlinked, failpoint.StorageTrimDirSynced,
}

// paceVolume is the configuration parent and children share: every limit
// near its smallest.
func paceVolume(c *Config) {
	trimOn(c)
	c.Limits.IOBytes = 4 << 10
	c.Apply.MaxFrames, c.Apply.MaxBytes = 256, 256<<10
	c.Storage.Limits.Operations = 128
	c.Segment.MaximumBytes, c.Segment.Recovery.Limits.Segments = 16<<10, 16
}

// largeVolume has the default limits and a small checkpoint interval. The
// redo bound (R5) is ten intervals, 160 KiB, while 1/16 of the replay bytes
// is 4 MiB. The store's own cut counts catalog keys and comes only after
// several of these writes, beyond the bound: only redoDue keeps the suffix of
// a kill within it. A write stays below half the bound, as redoDue requires.
func largeVolume(c *Config) {
	trimOn(c)
	c.Storage.IntervalBytes = 16 << 10
}

const largeWrite = 64 << 10

// TestKilledLargeWritesReopen (review N1): a run of large writes is killed
// before a commit's record is written, so its whole layer is suffix. The
// journal bytes of a layer far exceed its catalog bytes; every start still
// finds a suffix it may redo.
func TestKilledLargeWritesReopen(t *testing.T) {
	f := &fixture{t: t, backend: "os", counter: 20000, base: t.TempDir()}
	setupIn(t, f)
	largeVolume(&f.c)
	// Before the first floor a kill inside a rewrite is a refused reuse and a
	// rebuild from genesis (S5), so the volume trims once first.
	f.start()
	l := &historyLoad{f: f, name: "before the kills"}
	for l.open(); f.service.Trim().Trims == 0; l.i++ {
		if l.i == 1000 {
			t.Fatalf("no trim: %+v", f.service.Trim())
		}
		l.run(fsapi.Command{Operation: fsapi.Write, Handle: l.h, Data: make([]byte, largeWrite)})
	}
	f.stop()
	for run := range uint64(12) {
		hook := []failpoint.Name{failpoint.StorageCommitPages, failpoint.StorageCut, failpoint.StorageCommitReread}[run%3]
		runPaceChild(t, paceChild{Paths: f.paths, Selection: f.c.Selection, Run: run, Hook: hook, Nth: 3 + run%4, Large: true})
	}
	f.start()
	h, code := openFile(f, "kept")
	if code != fsapi.OK {
		t.Fatal(code)
	}
	f.ok(fsapi.Command{Operation: fsapi.Write, Handle: h, Data: make([]byte, largeWrite)})
}

// TestKilledRunsNeverFillHistory: one volume is killed again and again, at
// random points of the commit and the trim, after far fewer commands than a
// limit takes. No run is refused a start or gets NO_SPACE.
func TestKilledRunsNeverFillHistory(t *testing.T) {
	const kills = 60
	for _, seed := range []uint64{1, 2, 3} {
		t.Run("", func(t *testing.T) {
			t.Parallel()
			f := &fixture{t: t, backend: "os", counter: 20000, base: t.TempDir()}
			setupIn(t, f)
			paceVolume(&f.c)
			rng := rand.New(rand.NewPCG(seed, 5))
			for run := range kills {
				spec := paceChild{Paths: f.paths, Selection: f.c.Selection, Run: uint64(run), Hook: paceHooks[rng.IntN(len(paceHooks))], Nth: 2 + rng.Uint64N(5)}
				if spec.Hook == failpoint.StorageApplyMerged {
					spec.Nth = 10 + rng.Uint64N(100)
				}
				runPaceChild(t, spec)
			}
			f.start()
			// Numbers no killed run used: one that died between a create and
			// its remove left the name.
			first := kills * paceRunNames
			l := &historyLoad{f: f, name: "after the kills", i: first, want: make([]byte, loadBytes)}
			h, code := openFile(f, "kept")
			if code != fsapi.OK {
				t.Fatal(code)
			}
			for l.h = h; l.i < first+400; {
				l.write()
				l.churn()
			}
			l.trimmed()
		})
	}
}

func runPaceChild(t *testing.T, spec paceChild) {
	t.Helper()
	raw, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestPaceChild$", "-test.count=1")
	cmd.Env = append(os.Environ(), paceChildEnv+"="+string(raw))
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != opidChildExit {
		t.Fatalf("run %d did not die at hit %d of %s: %v\n%s", spec.Run, spec.Nth, spec.Hook, err, out)
	}
}

// TestPaceChild is the child process of TestKilledRunsNeverFillHistory and
// TestKilledLargeWritesReopen. It does nothing in a normal run.
func TestPaceChild(t *testing.T) {
	raw := os.Getenv(paceChildEnv)
	if raw == "" {
		t.Skip("child: run only by the tests that kill it")
	}
	var spec paceChild
	if err := json.Unmarshal([]byte(raw), &spec); err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, backend: "os", c: fixtureConfig("os")}
	var roots []*vfs.OS
	for _, dir := range spec.Paths {
		root, err := vfs.NewOS(t.Context(), dir)
		if err != nil {
			t.Fatal(err)
		}
		roots = append(roots, root)
	}
	f.c.Source, f.c.Reservations = roots[0], roots[1]
	f.c.Workspace = Workspace{ID: uid(30000 + spec.Run), Data: roots[2], Journal: roots[3], Progress: roots[4]}
	f.c.Selection = spec.Selection
	if spec.Large {
		largeVolume(&f.c)
	} else {
		paceVolume(&f.c)
	}
	started := make(chan *Service, 1)
	f.c.Storage.Failpoints = killAt(t, spec, started)
	f.start()
	started <- f.service
	runUntilKilled(t, f, spec)
}

// killAt arms the child's death. The commit's points are hit beside the
// worker, and a death inside its write to the journal can tear the frame,
// which every start refuses (gc5, 9c5) and which is not what these tests ask.
// There the commit is held until no append runs: the source lock is free, or
// for 200 ms nothing moved, because the start or a write waits for this very
// commit. The other points are the worker's own or, in a trim, exclude it.
func killAt(t *testing.T, spec paceChild, started <-chan *Service) *failpoint.Registry {
	t.Helper()
	reg, ctl := failpoint.NewForTesting()
	rule := failpoint.Rule{Action: failpoint.Crash, ExitCode: opidChildExit, Nth: spec.Nth}
	beside := slices.Contains([]failpoint.Name{failpoint.StorageCommitPages, failpoint.StorageCommitMeta, failpoint.StorageCommitReread, failpoint.StorageCommitFloorChosen}, spec.Hook)
	if beside {
		rule = failpoint.Rule{Action: failpoint.Block, Nth: spec.Nth}
	}
	at, err := ctl.Enable(spec.Hook, rule)
	if err != nil {
		t.Fatal(err)
	}
	if beside {
		go func() {
			<-at.Triggered()
			end := time.After(200 * time.Millisecond)
			var s *Service
			for s == nil || !s.sourceCut.TryLock() {
				select {
				case s = <-started:
				case <-end:
					os.Exit(opidChildExit)
				case <-time.After(100 * time.Microsecond):
				}
			}
			os.Exit(opidChildExit)
		}()
	}
	return reg
}

func runUntilKilled(t *testing.T, f *fixture, spec paceChild) {
	t.Helper()
	l := &historyLoad{f: f, name: "killed run", i: int(spec.Run) * paceRunNames, want: make([]byte, loadBytes)}
	h, code := openFile(f, "kept")
	switch code {
	case fsapi.OK:
		l.h = h
	case fsapi.NotFound: // the first run, or one before it died first
		l.want = nil
		l.open()
	default:
		t.Fatalf("open: %v, %+v", code, f.service.writer.Usage())
	}
	for i := 0; spec.Large && i < 1000; i++ {
		l.run(fsapi.Command{Operation: fsapi.Write, Handle: l.h, Data: bytes.Repeat([]byte{byte(i)}, largeWrite)})
	}
	for l.i < int(spec.Run+1)*paceRunNames-6 { // one round takes six numbers
		l.write()
		l.churn()
	}
}
