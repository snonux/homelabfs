package storagecrash

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/index"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Task 9c5, test plan of docs/design/Torn-tail-repair.md. A child leaves half a
// frame, a start refuses it, the repair cuts it, and a start then serves every
// acknowledged command.

// repairer is the operator's command over the volume: src instead of the
// source on disk if it is set, reg for its failpoints, change for the rest.
type repairer struct {
	v      volume
	src    storage.Filesystem
	reg    *failpoint.Registry
	change func(*fsservice.Config)
}

func (r repairer) with(t *testing.T, run func(fsservice.Config, *fsservice.KeptStore) (fsservice.TailPlan, error)) (fsservice.TailPlan, error) {
	t.Helper()
	n := attach(t, r.v, r.reg)
	defer n.close()
	n.c.Storage.Reuse = r.v.Reuse // as node.start
	if r.src != nil {
		n.c.Source = r.src
	}
	var kept *fsservice.KeptStore
	if k := latestWorkspace(r.v.Base); r.v.Reuse && k > 0 {
		dir := workspaceDir(r.v.Base, k)
		kept = &fsservice.KeptStore{Name: filepath.Base(dir), Data: n.open(filepath.Join(dir, "data"))}
	}
	if r.change != nil {
		r.change(&n.c)
	}
	return run(n.c, kept)
}

func (r repairer) plan(t *testing.T) (fsservice.TailPlan, error) {
	t.Helper()
	return r.with(t, func(c fsservice.Config, kept *fsservice.KeptStore) (fsservice.TailPlan, error) {
		return fsservice.PlanTailRepair(t.Context(), c, kept)
	})
}

func (r repairer) repair(t *testing.T, confirm string) error {
	t.Helper()
	store := workspaceDir(r.v.Base, latestWorkspace(r.v.Base))
	before := map[string]string{}
	if _, err := os.Stat(store); err == nil {
		before = fileTree(t, store)
	}
	_, err := r.with(t, func(c fsservice.Config, kept *fsservice.KeptStore) (fsservice.TailPlan, error) {
		return fsservice.RepairTail(t.Context(), c, kept, confirm)
	})
	if len(before) > 0 {
		if err := sameTree(before, fileTree(t, store)); err != nil {
			t.Fatalf("the repair changed the store: %v", err)
		}
	}
	return err
}

// copyVolume copies v with its modes, so that one killed volume serves many cases.
func copyVolume(t *testing.T, v volume) volume {
	t.Helper()
	to := t.TempDir()
	err := filepath.WalkDir(v.Base, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == v.Base {
			return err
		}
		rel, _ := filepath.Rel(v.Base, p)
		if d.IsDir() {
			return os.Mkdir(filepath.Join(to, rel), 0o700)
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(to, rel), raw, 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}
	v.Base = to
	return v
}

// startTorn starts v and requires the refusal of a torn tail, which changes no
// journal byte and names the page for the operator.
func startTorn(t *testing.T, v volume, src storage.Filesystem) segment.Tail {
	t.Helper()
	before := fileTree(t, filepath.Join(v.Base, "source"))
	n := attach(t, v, nil)
	defer n.close()
	if src != nil {
		n.c.Source = src
	}
	err := n.start(latestWorkspace(v.Base) + 1)
	var torn *segment.TornTail
	if !errors.As(err, &torn) {
		t.Fatalf("start over half a frame: %v", err)
	}
	if !strings.Contains(err.Error(), fsservice.TailRunbook) {
		t.Fatalf("the refusal does not name the runbook: %v", err)
	}
	if err = sameTree(before, fileTree(t, filepath.Join(v.Base, "source"))); err != nil {
		t.Fatalf("the refused start: %v", err)
	}
	return torn.Tail
}

// logLines keeps what a service logs.
type logLines struct {
	mu    sync.Mutex
	lines []string
}

func (l *logLines) logf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
}

func (l *logLines) all() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.lines, "\n")
}

// requireServes starts v twice, with a clean stop between, and compares it.
func requireServes(t *testing.T, v volume, src storage.Filesystem, want map[string][]byte) {
	t.Helper()
	for i := range 2 {
		n := attach(t, v, nil)
		if src != nil {
			n.c.Source = src
		}
		var log logLines
		n.c.Logf = log.logf
		if err := n.start(latestWorkspace(v.Base) + 1); err != nil {
			n.close()
			t.Fatalf("start %d of 2 after the cut: %v\nlog:\n%s", i+1, err, log.all())
		}
		if s := n.service.Reuse(); v.Reuse && !s.Reused {
			n.close()
			t.Fatalf("start %d after the cut did not reuse the store: %+v", i+1, s)
		}
		got, err := n.snapshot()
		if err == nil {
			if d := diff(got, want); d != "" {
				err = errors.New(d)
			}
		}
		// A client sees only a code. Why the volume gave it is in its state and its log.
		state := n.service.Status()
		if err = errors.Join(err, n.stop()); err != nil {
			n.close()
			t.Fatalf("start %d of 2 after the cut: %v\nstate %d %q, writes refused %q, pass %+v\nlog:\n%s",
				i+1, err, state.State, state.WaitReason, state.WritesRefused, state.Pass, log.all())
		}
		n.close()
	}
}

// killedInFrame kills a child between a short write of the case's frame and its
// undo, and returns what was acknowledged.
func killedInFrame(t *testing.T, c crashCase) (volume, map[string][]byte) {
	t.Helper()
	c.Hook, c.Nth, c.Arm, c.CutLess = "segment.before-undo", 1, armLive, 1
	v := format(t, t.TempDir())
	v.Reuse, v.Trim = c.Reuse, c.Trim
	rep, err := crash(t, v, c)
	if err != nil || !rep.killed {
		t.Fatalf("%s: killed %v, %v\n%s", c.name(), rep.killed, err, rep.output)
	}
	want, _, err := ackedModel(c.script(), rep)
	if err != nil {
		t.Fatal(err)
	}
	return v, want
}

func (v volume) source(name string) string { return filepath.Join(v.Base, "source", name) }

// repairAndServe is the whole way of the operator, with the dry run's promise.
func repairAndServe(t *testing.T, v volume, want map[string][]byte) {
	t.Helper()
	tail := startTorn(t, v, nil)
	raw, err := os.ReadFile(v.source(tail.Name))
	if err != nil {
		t.Fatal(err)
	}
	before := fileTree(t, v.Base)
	plan, err := repairer{v: v}.plan(t)
	if err != nil {
		t.Fatal(err)
	}
	if err = sameTree(before, fileTree(t, v.Base)); err != nil {
		t.Fatalf("the dry run: %v", err)
	}
	if plan.Boundary != tail.Boundary || plan.Size != tail.Size || (plan.Record != nil) != v.Reuse {
		t.Fatalf("plan %+v, tail %+v", plan, tail)
	}
	if err = (repairer{v: v}).repair(t, plan.Digest); err != nil {
		t.Fatal(err)
	}
	if now, err := os.ReadFile(v.source(tail.Name)); err != nil || !bytes.Equal(now, raw[:tail.Boundary]) {
		t.Fatalf("the segment has %d bytes: %v", len(now), err)
	}
	if kept, err := os.ReadFile(v.source(plan.Evidence)); err != nil || !bytes.Equal(kept, raw[tail.Boundary:]) {
		t.Fatalf("the evidence has %d bytes: %v", len(kept), err)
	}
	if _, err = (repairer{v: v}).plan(t); !errors.Is(err, segment.ErrNoTornTail) {
		t.Fatalf("after the cut: %v", err)
	}
	if v.Trim {
		if err = guardOn(indexPath(v, 0)); err != nil {
			t.Fatal(err)
		}
	}
	requireServes(t, v, nil, want)
}

var tornModes = map[string]crashCase{
	"off":   {Seed: 1, Ops: 120},
	"reuse": {Seed: 1, Ops: 120, Reuse: true},
	"trim":  {Seed: 1, Ops: 120, Reuse: true, Trim: true},
}

func TestTornTailCut(t *testing.T) {
	for mode, c := range tornModes {
		for kind := range cutKinds {
			if kind == "open" {
				continue // no torn tail: the start removes such a segment (task b65)
			}
			c.CutFrame, c.CutAt = kind, 60
			if kind == "seal" {
				c.CutAt = 1
				if c.Trim {
					c.CutAt = 4 // after the first floor
				}
			}
			c := c // the kinds of one mode run beside each other, after the loop: one case for all was the last kind's
			t.Run(mode+"/"+kind, func(t *testing.T) {
				t.Parallel()
				v, want := killedInFrame(t, c)
				tail := startTorn(t, copyVolume(t, v), nil)
				whole := tail.Size - tail.Boundary + 1
				for _, keep := range []int64{1, 143, 144, whole / 2, whole - 1} {
					w := copyVolume(t, v)
					if err := os.Truncate(w.source(tail.Name), tail.Boundary+keep); err != nil {
						t.Fatal(err)
					}
					repairAndServe(t, w, want)
				}
			})
		}
	}
	// A start that was killed after it read the journal, then a power cut that
	// tears the frame which was in flight before.
	t.Run("recover", func(t *testing.T) {
		t.Parallel()
		v, want, _ := killedTrimReports(t, midRun)
		c := midRun
		c.Arm, c.Hook, c.Nth, c.CutNth = armRedo2, failpoint.RecoverIndexOpened, 1, 0
		if r, err := runChild(t, v, c); err != nil || !r.killed {
			t.Fatalf("the killed start: %v, %v", r.killed, err)
		}
		tearLast(t, v)
		repairAndServe(t, v, want)
	})
}

// tearLast cuts the last frame of the journal in half.
func tearLast(t *testing.T, v volume) frameAt {
	t.Helper()
	frames, _ := sourceFrames(t, v)
	last := frames[len(frames)-1]
	if err := os.Truncate(probeFile(v, last), last.offset+int64(last.size)/2); err != nil {
		t.Fatal(err)
	}
	return last
}

func probeFile(v volume, f frameAt) string {
	return v.source(filepath.Join(baseConfig().Stream.Directory(), f.file))
}

// TestStopSeedsTorn: a random frame, cut at a random byte, in a random mode.
func TestStopSeedsTorn(t *testing.T) {
	kinds, modes := []string{"mutation", "commit", "pin"}, []string{"off", "reuse", "trim"}
	for seed := range uint64(12) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			rng := rand.New(rand.NewPCG(seed, 9))
			c := tornModes[modes[seed%3]]
			c.Seed, c.CutFrame, c.CutAt = seed+1, kinds[rng.IntN(3)], 1+rng.Uint64N(60)
			v, want := killedInFrame(t, c)
			tail := startTorn(t, copyVolume(t, v), nil)
			keep := 1 + rng.Int64N(tail.Size-tail.Boundary)
			t.Logf("%s, %d of %d bytes", c.name(), keep, tail.Size-tail.Boundary+1)
			if err := os.Truncate(v.source(tail.Name), tail.Boundary+keep); err != nil {
				t.Fatal(err)
			}
			if !v.Trim || guardOn(indexPath(v, 0)) == nil {
				repairAndServe(t, v, want)
				return
			}
			// Before the first floor there is no guard to be on.
			v.Trim = false
			repairAndServe(t, v, want)
		})
	}
}

// TestTornTailUndoFailed: the undo of a write on a full dataset cut the file and
// a power loss takes that back. The repair is then the only way out.
func TestTornTailUndoFailed(t *testing.T) {
	t.Parallel()
	v, _, want := killedTrimReports(t, midRun)
	sim, _ := simSource(t, v)
	src := &fullSource{ownedSim: ownedSim{sim}, durable: make(chan struct{})}
	n, err := startOn(t, v, src, nil)
	if err != nil {
		t.Fatal(err)
	}
	src.set(true, false)
	create := fsapi.Command{Operation: fsapi.Create, Parent: n.c.Storage.Root, Name: "full", Mode: 0o600, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}}
	if r, err := n.try(create); err != nil || r.Code == fsapi.OK {
		t.Fatalf("create on the full dataset: %v, %v", r.Code, err)
	}
	n.close()
	sim.Crash()
	startTorn(t, v, ownedSim{sim})
	r := repairer{v: v, src: ownedSim{sim}}
	plan, err := r.plan(t)
	if err != nil {
		t.Fatal(err)
	}
	if err = r.repair(t, plan.Digest); err != nil {
		t.Fatal(err)
	}
	sim.Crash() // right after "done"
	requireServes(t, v, ownedSim{sim}, want)
}

// journalOf is every journal byte of a simulated source.
func journalOf(t *testing.T, v volume, sim *vfs.Simulator) string {
	t.Helper()
	var all strings.Builder
	for _, f := range segmentFiles(t, v) {
		name := filepath.Join(baseConfig().Stream.Directory(), f.name)
		fmt.Fprintf(&all, "%s %x\n", name, simBytes(t, sim, name))
	}
	return all.String()
}

func simBytes(t *testing.T, sim *vfs.Simulator, name string) []byte {
	t.Helper()
	info, err := sim.Stat(t.Context(), name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	f, err := sim.Open(t.Context(), name, os.O_RDONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	b := make([]byte, info.Size)
	if n, err := f.ReadAt(t.Context(), b, 0); n != len(b) {
		t.Fatal(err)
	}
	return b
}

// TestTornTailPowerCut: a power cut tears the unsynced last frame in many ways.
// Half a frame is repaired; everything else opens, or refuses a start and the
// repair alike and stays as it is.
func TestTornTailPowerCut(t *testing.T) {
	t.Parallel()
	killed, before, after := killedTrimReports(t, midRun)
	torn := 0
	last := lastFrame(t, killed)
	for seed := range uint64(60) {
		// vfs.Tear's model, but only on the frame that no sync covers: a random
		// size, of which a random part was written and the rest is zeros.
		rng := rand.New(rand.NewPCG(seed, 5))
		left := make([]byte, rng.IntN(last.size+1))
		copy(left[:rng.IntN(len(left)+1)], last.data)
		v := copyVolume(t, killed)
		if err := os.Truncate(probeFile(v, last), last.offset); err != nil {
			t.Fatal(err)
		}
		addTail(t, v, left)
		sim := simFrom(t, v, vfs.Config{})
		r := repairer{v: v, src: ownedSim{sim}}
		bytesBefore := journalOf(t, v, sim)
		plan, err := r.plan(t)
		if journalOf(t, v, sim) != bytesBefore {
			t.Fatalf("seed %d: the dry run changed the journal", seed)
		}
		switch {
		case err == nil:
			torn++
			startTorn(t, v, ownedSim{sim})
			if err = r.repair(t, plan.Digest); err != nil {
				t.Fatalf("seed %d: %v", seed, err)
			}
			sim.Crash()
			requireServes(t, v, ownedSim{sim}, before)
		case errors.Is(err, segment.ErrNoTornTail):
			want := before
			if len(left) == last.size {
				want = after
			}
			requireServes(t, v, ownedSim{sim}, want)
		default:
			// A header with other bytes: C5 if it is not all there, else C4, as
			// for the start.
			var refused *fsservice.TailRefused
			if !errors.As(err, &refused) || refused.Condition != 4 && refused.Condition != 5 {
				t.Fatalf("seed %d: %v", seed, err)
			}
			if err := r.repair(t, strings.Repeat("0", 64)); err == nil || journalOf(t, v, sim) != bytesBefore {
				t.Fatalf("seed %d: damage was cut: %v", seed, err)
			}
			if n, err := startOn(t, v, sim, nil); err == nil {
				n.close()
				t.Fatalf("seed %d: the start takes what the repair refuses", seed)
			}
		}
	}
	if torn < 5 {
		t.Fatalf("only %d seeds left half a frame", torn)
	}
	t.Logf("%d of 60 seeds left half a frame", torn)
}

func requireCondition(t *testing.T, err error, condition int) {
	t.Helper()
	var r *fsservice.TailRefused
	if !errors.As(err, &r) || r.Condition != condition || !strings.HasPrefix(err.Error(), fmt.Sprintf("torn tail repair refused: C%d: ", condition)) {
		t.Fatalf("got %v, want a refusal by C%d", err, condition)
	}
	t.Log(err)
}

// addTail appends to the last segment and returns its path.
func addTail(t *testing.T, v volume, tail []byte) {
	t.Helper()
	files := segmentFiles(t, v)
	f, err := os.OpenFile(probeFile(v, frameAt{file: files[len(files)-1].name}), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.Write(tail); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
}

func lengthened(frame []byte, by uint32) []byte {
	b := bytes.Clone(frame)
	for _, at := range []int{20, 24} {
		binary.BigEndian.PutUint32(b[at:], binary.BigEndian.Uint32(b[at:])+by)
	}
	return b
}

// refusals are states that must not be cut, one or more per condition. Each
// begins with a floored volume killed in flight, its last frame torn.
func refusals() []struct {
	name      string
	condition int
	plant     func(*testing.T, volume, frameAt)
	change    func(*fsservice.Config)
} {
	edit := func(fn func(index.Writer) error) func(*testing.T, volume, frameAt) {
		return func(t *testing.T, v volume, _ frameAt) { editIndex(t, v, fn) }
	}
	record := func(change func(*index.Checkpoint)) func(*testing.T, volume, frameAt) {
		return edit(func(w index.Writer) error {
			raw, _, err := w.Get(index.Meta, index.StateKey)
			if err != nil {
				return err
			}
			rec, err := index.DecodeCheckpoint(raw)
			if err != nil {
				return err
			}
			change(&rec)
			if raw, err = index.EncodeCheckpoint(rec); err != nil {
				return err
			}
			return w.Put(index.Meta, index.StateKey, raw)
		})
	}
	write := func(at int64, b []byte) func(*testing.T, volume, frameAt) {
		return func(t *testing.T, v volume, last frameAt) {
			f, err := os.OpenFile(probeFile(v, last), os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = f.WriteAt(b, last.offset+at); err != nil {
				t.Fatal(err)
			}
			_ = f.Close()
		}
	}
	return []struct {
		name      string
		condition int
		plant     func(*testing.T, volume, frameAt)
		change    func(*fsservice.Config)
	}{
		{"protocol", 2, nil, func(c *fsservice.Config) { c.Protocol = struct{ fsservice.Protocol }{} }},
		{"no-validation", 2, nil, func(c *fsservice.Config) { c.Validation = nil }},
		{"partner-stream", 2, nil, func(c *fsservice.Config) { c.Stream.Kind = 2 }},
		{"floor-gone", 3, func(t *testing.T, v volume, _ frameAt) {
			if err := os.Remove(probeFile(v, frameAt{file: segmentFiles(t, v)[0].name})); err != nil {
				t.Fatal(err)
			}
		}, nil},
		{"damaged-frame-before", 4, write(-1, []byte{0xa5}), nil},
		{"zeros", 4, func(t *testing.T, v volume, last frameAt) {
			write(0, make([]byte, last.size))(t, v, last)
		}, nil},
		{"garbage", 5, func(t *testing.T, v volume, last frameAt) {
			if err := os.Truncate(probeFile(v, last), last.offset); err != nil {
				t.Fatal(err)
			}
			addTail(t, v, bytes.Repeat([]byte{0xff}, 100))
		}, nil},
		{"both-lengths", 6, func(t *testing.T, v volume, last frameAt) {
			write(0, lengthened(last.data, 4096))(t, v, last)
		}, nil},
		{"whole-frame-behind", 6, func(t *testing.T, v volume, last frameAt) {
			write(0, lengthened(last.data, 8192))(t, v, last)
			addTail(t, v, last.data)
		}, nil},
		{"index-damaged", 7, func(t *testing.T, v volume, _ frameAt) {
			if err := os.WriteFile(indexPath(v, 0), []byte("damaged"), 0o600); err != nil {
				t.Fatal(err)
			}
		}, nil},
		{"index-gone", 7, func(t *testing.T, v volume, _ frameAt) {
			if err := os.Remove(indexPath(v, 0)); err != nil {
				t.Fatal(err)
			}
		}, nil},
		{"no-record", 7, edit(func(w index.Writer) error { return w.Delete(index.Meta, index.StateKey) }), nil},
		{"other-frame", 7, record(func(c *index.Checkpoint) {
			c.Through.Frame.SHA256[0]++
			c.Applied = c.Through.Frame
		}), nil},
		{"redo-bucket", 8, edit(func(w index.Writer) error { return w.Put(index.Redo, []byte("a"), []byte("1")) }), nil},
		{"guard-gone", 8, edit(func(w index.Writer) error {
			return errors.Join(w.DeleteBucket(index.S6bOpen), w.Delete(index.Meta, index.S6bEpochKey))
		}), nil},
	}
}

func TestTornTailRefusals(t *testing.T) {
	t.Parallel()
	killed, _, _ := killedTrimReports(t, midRun)
	last := tearLast(t, killed)
	for _, c := range refusals() {
		t.Run(c.name, func(t *testing.T) {
			v := copyVolume(t, killed)
			if _, err := (repairer{v: v}).plan(t); err != nil {
				t.Fatalf("fixture: %v", err)
			}
			if c.plant != nil {
				c.plant(t, v, last)
			}
			before := fileTree(t, v.Base)
			r := repairer{v: v, change: c.change}
			_, err := r.plan(t)
			requireCondition(t, err, c.condition)
			requireCondition(t, r.repair(t, strings.Repeat("0", 64)), c.condition)
			if err = sameTree(before, fileTree(t, v.Base)); err != nil {
				t.Fatal(err)
			}
		})
	}
	t.Run("tail-changed", func(t *testing.T) { tornTailChanged(t, copyVolume(t, killed), last) })
	t.Run("changed-by-the-sync", func(t *testing.T) { tornTailUnstable(t, copyVolume(t, killed), last) })
	t.Run("evidence-differs", func(t *testing.T) {
		v := copyVolume(t, killed)
		plan, err := repairer{v: v}.plan(t)
		if err != nil {
			t.Fatal(err)
		}
		reg := failAt(t, failpoint.RepairEvidenceSynced)
		requireCondition(t, (repairer{v: v, reg: reg}).repair(t, plan.Digest), 10)
		if err = os.WriteFile(v.source(plan.Evidence), []byte("other"), 0o600); err != nil {
			t.Fatal(err)
		}
		before := fileTree(t, v.Base)
		requireCondition(t, (repairer{v: v}).repair(t, plan.Digest), 10)
		if err = sameTree(before, fileTree(t, v.Base)); err != nil {
			t.Fatal(err)
		}
	})
}

// tornTailChanged (C10): the confirmed plan is not the one that is there now.
func tornTailChanged(t *testing.T, v volume, last frameAt) {
	plan, err := repairer{v: v}.plan(t)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Truncate(probeFile(v, last), plan.Size-1); err != nil {
		t.Fatal(err)
	}
	before := fileTree(t, v.Base)
	for _, confirm := range []string{plan.Digest, plan.Digest[:32], "yes"} {
		requireCondition(t, (repairer{v: v}).repair(t, confirm), 10)
	}
	if err = sameTree(before, fileTree(t, v.Base)); err != nil {
		t.Fatal(err)
	}
}

// tornTailUnstable (C9): the tail is another one after the sync.
func tornTailUnstable(t *testing.T, v volume, last frameAt) {
	plan, err := repairer{v: v}.plan(t)
	if err != nil {
		t.Fatal(err)
	}
	reg, ctl := failpoint.NewForTesting()
	a, err := ctl.Enable(failpoint.RepairSynced, failpoint.Rule{Action: failpoint.Block, Nth: 1})
	if err != nil {
		t.Fatal(err)
	}
	shorter := make(chan error, 1)
	go func() {
		<-a.Triggered()
		shorter <- os.Truncate(probeFile(v, last), plan.Size-1)
		a.Release()
	}()
	requireCondition(t, (repairer{v: v, reg: reg}).repair(t, plan.Digest), 9)
	if err = <-shorter; err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(v.source("torn-evidence")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("evidence of a tail that is not there: %v", err)
	}
	requireCondition(t, (repairer{v: v, reg: failAt(t, failpoint.RepairSynced)}).repair(t, func() string {
		again, err := repairer{v: v}.plan(t)
		if err != nil {
			t.Fatal(err)
		}
		return again.Digest
	}()), 9)
}

// TestTornTailRecordNamesIt (C7): the index names the torn frame, so it was
// acknowledged or redone. With Trim off nothing else would refuse, and a start
// after a cut would silently serve without it (P5).
func TestTornTailRecordNamesIt(t *testing.T) {
	for _, trim := range []bool{false, true} {
		t.Run(fmt.Sprintf("trim-%v", trim), func(t *testing.T) {
			t.Parallel()
			c := midRun
			c.Trim = trim
			v, _, _ := killedTrimReports(t, c)
			n, err := startOn(t, v, nil, nil) // redoes the frame in flight
			if err != nil {
				t.Fatal(err)
			}
			if err = n.stop(); err != nil {
				t.Fatal(err)
			}
			n.close()
			rec, err := readGuard(indexPath(v, 0))
			if err != nil {
				t.Fatal(err)
			}
			end := lastFrame(t, v)
			if storage.MarkSequence(rec.record.Through) != end.seq {
				t.Fatalf("fixture: the record names %d of %d", storage.MarkSequence(rec.record.Through), end.seq)
			}
			if err = os.Truncate(probeFile(v, end), end.offset+int64(end.size)-1); err != nil {
				t.Fatal(err)
			}
			before := fileTree(t, v.Base)
			_, err = repairer{v: v}.plan(t)
			requireCondition(t, err, 7)
			want := fmt.Sprintf("torn tail repair refused: C7: checkpoint %d names frame %d, and frame %d is torn. It may have been acknowledged, or an earlier start redid it before it was synced; the files do not show which. Nothing was changed; keep the volume.", rec.record.Epoch, end.seq, end.seq)
			if err.Error() != want {
				t.Fatalf("got  %v\nwant %s", err, want)
			}
			if err = sameTree(before, fileTree(t, v.Base)); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// lastFrame finds the last frame by its lengths alone, from the start of the
// last segment.
func lastFrame(t *testing.T, v volume) (f frameAt) {
	t.Helper()
	files := segmentFiles(t, v)
	f.file = files[len(files)-1].name
	raw, err := os.ReadFile(probeFile(v, f))
	if err != nil {
		t.Fatal(err)
	}
	for at := 0; at < len(raw); at += f.size {
		f.offset, f.size = int64(at), int(binary.BigEndian.Uint32(raw[at+20:]))
		f.seq, f.data = binary.BigEndian.Uint64(raw[at+88:]), raw[at:at+f.size]
	}
	return f
}

// TestTornTailLyingSync pins the known limit of the design (P5): the last
// acknowledged frame is torn, which only storage that lied about a sync can do,
// and with Reuse off nothing on disk shows it. The plan says that it had no
// record to read, and the operator has to answer for the storage.
func TestTornTailLyingSync(t *testing.T) {
	t.Parallel()
	c := midRun
	c.Reuse, c.Trim, c.Lockstep = false, false, false
	v := format(t, t.TempDir())
	rep, err := crash(t, v, c)
	if err != nil || !rep.killed {
		t.Fatalf("killed %v, %v", rep.killed, err)
	}
	n := attach(t, v, nil)
	if err = n.start(latestWorkspace(v.Base) + 1); err != nil {
		t.Fatal(err)
	}
	if _, err = n.must(fsapi.Command{Operation: fsapi.Mkdir, Parent: n.c.Storage.Root, Name: "acknowledged", Mode: 0o700}); err != nil {
		t.Fatal(err)
	}
	n.close()
	end := lastFrame(t, v)
	if err = os.Truncate(probeFile(v, end), end.offset+int64(end.size)/2); err != nil {
		t.Fatal(err)
	}
	plan, err := repairer{v: v}.plan(t)
	if err != nil {
		t.Fatalf("the limit is gone; correct the design, the runbook and the plan's text: %v", err)
	}
	if plan.Record != nil {
		t.Fatalf("a record without Reuse: %+v", plan.Record)
	}
}

// Steps of a repair at which it is killed, with the hit.
var repairKills = []struct {
	point failpoint.Name
	nth   uint64
}{
	{failpoint.RepairSynced, 1}, {failpoint.RepairEvidenceWritten, 1}, {failpoint.RepairEvidenceWritten, 2}, {failpoint.RepairEvidenceWritten, 3},
	{failpoint.RepairEvidenceWritten, 4}, {failpoint.RepairEvidenceWritten, 5}, {failpoint.RepairEvidenceSynced, 1}, {failpoint.RepairTruncated, 1}, {failpoint.RepairDone, 1},
}

const repairEnv = "HFS_REPAIR_CHILD"

type repairSpec struct {
	Volume  volume
	Point   failpoint.Name
	Nth     uint64
	Confirm string
}

// TestRepairChild is the killed command. It does nothing in a normal run.
func TestRepairChild(t *testing.T) {
	raw := os.Getenv(repairEnv)
	if raw == "" {
		t.Skip("repair child: run only by TestTornTailKilledRepair")
	}
	var spec repairSpec
	if err := json.Unmarshal([]byte(raw), &spec); err != nil {
		t.Fatal(err)
	}
	reg, ctl := failpoint.NewForTesting()
	a, err := ctl.Enable(spec.Point, failpoint.Rule{Action: failpoint.Block, Nth: spec.Nth})
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		<-a.Triggered()
		_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
	}()
	t.Fatalf("not killed: %v", (repairer{v: spec.Volume, reg: reg}).repair(t, spec.Confirm))
}

// TestTornTailKilledRepair: the command is killed at every step. No byte of the
// tail is ever only in memory, a start refuses until the cut is made, and a
// second call ends with the volume served.
func TestTornTailKilledRepair(t *testing.T) {
	for _, mode := range []string{"off", "trim"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			c := tornModes[mode]
			c.CutFrame, c.CutAt = "commit", 60
			killed, want := killedInFrame(t, c)
			for _, k := range repairKills {
				t.Run(fmt.Sprintf("%s#%d", k.point, k.nth), func(t *testing.T) {
					killRepair(t, copyVolume(t, killed), want, repairSpec{Point: k.point, Nth: k.nth})
				})
			}
		})
	}
}

func killRepair(t *testing.T, v volume, want map[string][]byte, spec repairSpec) {
	plan, err := repairer{v: v}.plan(t)
	if err != nil {
		t.Fatal(err)
	}
	whole, err := os.ReadFile(v.source(plan.Segment))
	if err != nil {
		t.Fatal(err)
	}
	spec.Volume, spec.Confirm = v, plan.Digest
	raw, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestRepairChild$", "-test.count=1")
	cmd.Env = append(os.Environ(), repairEnv+"="+string(raw))
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
		t.Fatalf("not killed: %v\n%s", err, out)
	}
	now, err := os.ReadFile(v.source(plan.Segment))
	if err != nil {
		t.Fatal(err)
	}
	if spec.Point == failpoint.RepairTruncated || spec.Point == failpoint.RepairDone {
		requireEvidence(t, v, plan, whole)
		if !bytes.Equal(now, whole[:plan.Boundary]) {
			t.Fatalf("%d bytes after the cut", len(now))
		}
		if _, err = (repairer{v: v}).plan(t); !errors.Is(err, segment.ErrNoTornTail) {
			t.Fatalf("second call: %v", err)
		}
	} else {
		if !bytes.Equal(now, whole) {
			t.Fatal("the journal changed before the evidence was durable")
		}
		startTorn(t, v, nil)
		again, err := repairer{v: v}.plan(t)
		if err != nil || again.Digest != plan.Digest {
			t.Fatalf("second plan %s, %v; first %s", again.Digest, err, plan.Digest)
		}
		if err = (repairer{v: v}).repair(t, again.Digest); err != nil {
			t.Fatalf("second call: %v", err)
		}
		requireEvidence(t, v, plan, whole)
	}
	requireServes(t, v, nil, want)
}

func requireEvidence(t *testing.T, v volume, plan fsservice.TailPlan, whole []byte) {
	t.Helper()
	kept, err := os.ReadFile(v.source(plan.Evidence))
	if err != nil || !bytes.Equal(kept, whole[plan.Boundary:]) {
		t.Fatalf("evidence of %d bytes: %v", len(kept), err)
	}
	raw, err := os.ReadFile(v.source(segment.EvidenceNote(plan.Evidence)))
	var note fsservice.TailPlan
	if err != nil || json.Unmarshal(raw, &note) != nil || note.Digest != plan.Digest || note.Boundary != plan.Boundary {
		t.Fatalf("note %s: %v", raw, err)
	}
	entries, err := os.ReadDir(filepath.Dir(v.source(plan.Evidence)))
	if err != nil || len(entries) != 2 {
		t.Fatalf("evidence directory: %v, %v", entries, err)
	}
}

// TestTornTailRepairPowerCut: the power goes at every step instead. Segment and
// evidence together hold every byte of the tail, whatever the disk kept.
func TestTornTailRepairPowerCut(t *testing.T) {
	t.Parallel()
	killed, want, _ := killedTrimReports(t, midRun)
	last := tearLast(t, killed)
	name := filepath.Join(baseConfig().Stream.Directory(), last.file)
	losses := []vfs.Config{{}, {DataLoss: vfs.Keep, NamespaceLoss: vfs.Keep}}
	for seed := range uint64(3) {
		losses = append(losses, vfs.Config{Seed: seed + 1, DataLoss: vfs.Tear}, vfs.Config{Seed: seed + 1, DataLoss: vfs.Random, NamespaceLoss: vfs.Random})
	}
	for _, k := range repairKills {
		for i, loss := range losses {
			t.Run(fmt.Sprintf("%s#%d/loss-%d", k.point, k.nth, i), func(t *testing.T) {
				v := copyVolume(t, killed)
				sim := simFrom(t, v, loss)
				whole := simBytes(t, sim, name)
				r := repairer{v: v, src: ownedSim{sim}}
				plan, err := r.plan(t)
				if err != nil {
					t.Fatal(err)
				}
				r.reg = failNth(t, k.point, k.nth)
				if err = r.repair(t, plan.Digest); err == nil {
					t.Fatal("not cut off")
				}
				sim.Crash()
				r.reg = nil
				now := simBytes(t, sim, name)
				if !bytes.HasPrefix(whole, now) || int64(len(now)) < plan.Boundary {
					t.Fatalf("the segment has %d bytes, boundary %d", len(now), plan.Boundary)
				}
				if len(now) < len(whole) && !bytes.Equal(simBytes(t, sim, plan.Evidence), whole[plan.Boundary:]) {
					t.Fatal("bytes are gone that are not in the evidence")
				}
				if k.point == failpoint.RepairDone && int64(len(now)) != plan.Boundary {
					t.Fatal("the cut was not durable at the end")
				}
				if again, err := r.plan(t); err == nil {
					startTorn(t, v, ownedSim{sim})
					if err = r.repair(t, again.Digest); err != nil {
						t.Fatal(err)
					}
				} else if !errors.Is(err, segment.ErrNoTornTail) {
					t.Fatal(err)
				}
				requireServes(t, v, ownedSim{sim}, want)
			})
		}
	}
}

func failNth(t *testing.T, p failpoint.Name, nth uint64) *failpoint.Registry {
	t.Helper()
	reg, ctl := failpoint.NewForTesting()
	if _, err := ctl.Enable(p, failpoint.Rule{Action: failpoint.ReturnError, Nth: nth, Err: errors.New("power cut")}); err != nil {
		t.Fatal(err)
	}
	return reg
}

// simFrom copies the source into a simulator, all of it synced.
func simFrom(t *testing.T, v volume, config vfs.Config) *vfs.Simulator {
	t.Helper()
	ctx := context.Background()
	sim, err := vfs.NewSimulator(config)
	if err != nil {
		t.Fatal(err)
	}
	base := filepath.Join(v.Base, "source")
	err = filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
		rel, _ := filepath.Rel(base, p)
		if err != nil || rel == "." {
			return err
		}
		if d.IsDir() {
			return errors.Join(sim.Mkdir(ctx, rel, 0o700), sim.SyncDir(ctx, filepath.Dir(rel)))
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		f, err := sim.Open(ctx, rel, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		_, err = f.WriteAt(ctx, raw, 0)
		return errors.Join(err, f.Sync(ctx), f.Close(), sim.SyncDir(ctx, filepath.Dir(rel)))
	})
	if err != nil {
		t.Fatal(err)
	}
	return sim
}

// noSegmentSync fails every sync of a journal segment.
type noSegmentSync struct{ storage.Filesystem }

type failedSync struct{ vfs.File }

func (failedSync) Sync(context.Context) error     { return syscall.EIO }
func (failedSync) DataSync(context.Context) error { return syscall.EIO }

func (s noSegmentSync) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	f, err := s.Filesystem.Open(ctx, name, flag, perm)
	if err != nil || !strings.HasSuffix(name, ".hfj") {
		return f, err
	}
	return failedSync{f}, nil
}

// TestTornTailSyncFails (C9): what was read is not durable, so nothing is
// written, not even evidence.
func TestTornTailSyncFails(t *testing.T) {
	t.Parallel()
	v, _, _ := killedTrimReports(t, midRun)
	tearLast(t, v)
	plan, err := repairer{v: v}.plan(t)
	if err != nil {
		t.Fatal(err)
	}
	before := fileTree(t, v.Base)
	src, err := vfs.NewOS(t.Context(), filepath.Join(v.Base, "source"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = src.Close() }()
	requireCondition(t, (repairer{v: v, src: noSegmentSync{src}}).repair(t, plan.Digest), 9)
	if err = sameTree(before, fileTree(t, v.Base)); err != nil {
		t.Fatal(err)
	}
}

// TestTornTailReadsAgain (R4): the command does not say that it is done over a
// journal that ends elsewhere after its cut.
func TestTornTailReadsAgain(t *testing.T) {
	t.Parallel()
	v, _, _ := killedTrimReports(t, midRun)
	last := tearLast(t, v)
	plan, err := repairer{v: v}.plan(t)
	if err != nil {
		t.Fatal(err)
	}
	reg, ctl := failpoint.NewForTesting()
	a, err := ctl.Enable(failpoint.RepairTruncated, failpoint.Rule{Action: failpoint.Block, Nth: 1})
	if err != nil {
		t.Fatal(err)
	}
	before := lastFrameBefore(t, v, last.offset)
	go func() {
		<-a.Triggered()
		_ = os.Truncate(probeFile(v, last), before)
		a.Release()
	}()
	if err = (repairer{v: v, reg: reg}).repair(t, plan.Digest); err == nil || !strings.Contains(err.Error(), "the cut is durable, but the journal") {
		t.Fatalf("got %v", err)
	}
}

// lastFrameBefore is the offset of the frame that ends at end.
func lastFrameBefore(t *testing.T, v volume, end int64) (at int64) {
	t.Helper()
	raw, err := os.ReadFile(probeFile(v, frameAt{file: segmentFiles(t, v)[len(segmentFiles(t, v))-1].name}))
	if err != nil {
		t.Fatal(err)
	}
	for next := int64(0); next < end; next += int64(binary.BigEndian.Uint32(raw[next+20:])) {
		at = next
	}
	return at
}
