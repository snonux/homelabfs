package storagecrash

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/apply"
	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Storage step S6b commit 2 (task m65; plan sections 2 and 4, J1-J3): J0
// syncs the journal suffix before a floored start reads a frame.

// s6bJ0Cases are the harness cases of recover.journal-synced. The plan's
// journal-synced#1/redo2 needs the redo2 arm (commit 7); until then the
// point is killed in the recover arm with Trim on.
func s6bJ0Cases() []crashCase {
	return []crashCase{{Hook: failpoint.RecoverJournalSynced, Nth: 1, Arm: armRecover, CutNth: 110, Seed: 1, Ops: 120, Reuse: true, Trim: true}}
}

// killedTrimReports is killedTrim with the child's reports and the
// script's model: before the in-flight op, and with it applied. The case
// says whether Trim is on (task gc5: J0 runs without it too).
func killedTrimReports(t *testing.T, c crashCase) (v volume, before, after map[string][]byte) {
	t.Helper()
	v = format(t, t.TempDir())
	v.Reuse, v.Trim = true, c.Trim
	rep, err := crash(t, v, c)
	if err != nil || !rep.killed || rep.inFlight < 0 {
		t.Fatalf("%s: killed %v, in flight %d, %v", c.name(), rep.killed, rep.inFlight, err)
	}
	ops := c.script()
	before, _, err = ackedModel(ops, rep)
	if err != nil {
		t.Fatal(err)
	}
	after = clone(before)
	ops[rep.inFlight].applyTo(after)
	return v, before, after
}

// sourceFrames lists the journal's frames after the kept record's floor
// with their segment file and offset (on the os source).
type frameAt struct {
	seq    uint64
	file   string
	offset int64
	size   int
	data   []byte
}

func sourceFrames(t *testing.T, v volume) (frames []frameAt, rec guardFound) {
	t.Helper()
	ctx := context.Background()
	rec, err := readGuard(indexPath(v, 0))
	if err != nil {
		t.Fatal(err)
	}
	src, err := vfs.NewOS(ctx, filepath.Join(v.Base, "source"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = src.Close() }()
	stream := baseConfig().Stream
	first, err := segment.FirstRetained(ctx, src, stream, segment.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	anchor := rec.record.Floor
	if first > storage.MarkSequence(anchor)+1 {
		anchor = rec.record.NextFloor
	}
	var opts segment.RecoveryOptions
	pos := v.Selection.Through.Position
	pos.Sequence = 1
	if storage.MarkSequence(anchor) != 0 {
		ref := apply.FrameOf(anchor)
		opts = segment.RecoveryOptions{PreviousSeal: &ref, Trimmed: true}
		pos = ref.Position
		pos.Sequence++
	}
	r, err := segment.OpenReader(ctx, src, stream, opts, pos)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	files := segmentFiles(t, v)
	offsets := map[string]int64{}
	for {
		e, err := r.Next(ctx)
		if err != nil {
			break
		}
		seq := e.Reference.Position.Sequence
		file := ""
		for _, f := range files {
			if f.first <= seq {
				file = f.name
			}
		}
		frames = append(frames, frameAt{seq, file, offsets[file], len(e.Bytes), append([]byte(nil), e.Bytes...)})
		offsets[file] += int64(len(e.Bytes))
	}
	for _, f := range files {
		if f.first <= storage.MarkSequence(anchor) {
			continue // a trim's leftover at or below the anchor
		}
		if offsets[f.name] != f.size {
			t.Fatalf("segment %s: frames cover %d of %d bytes", f.name, offsets[f.name], f.size)
		}
	}
	return frames, rec
}

type segFile struct {
	name  string
	first uint64
	size  int64
}

func segmentFiles(t *testing.T, v volume) []segFile {
	t.Helper()
	dir := filepath.Join(v.Base, "source", baseConfig().Stream.Directory())
	var out []segFile
	for _, name := range journalFiles(t, v) {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		var first uint64
		for _, c := range name[:20] {
			first = first*10 + uint64(c-'0')
		}
		out = append(out, segFile{name, first, info.Size()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].first < out[j].first })
	return out
}

// simSource copies the volume's source root into a simulator. Every byte
// is synced except the last frame, the killed run's in-flight one (killed
// before its apply), which is written and left unsynced: what a kill
// between a frame's write and its sync leaves (J1). Only a frame never
// applied can be unsynced: the writer syncs a frame before it is applied,
// so the frames before it after the mark were synced (marking them
// unsynced too modelled a state no kill leaves, and failed under load,
// when the floor lags and applied frames follow the mark).
func simSource(t *testing.T, v volume) (*vfs.Simulator, int) {
	return simSourceWith(t, v, vfs.Config{})
}

// simSourceWith is simSource with the simulator's loss mode and seed.
func simSourceWith(t *testing.T, v volume, config vfs.Config) (*vfs.Simulator, int) {
	t.Helper()
	ctx := context.Background()
	frames, rec := sourceFrames(t, v)
	through := storage.MarkSequence(rec.record.Through)
	if len(frames) == 0 || frames[len(frames)-1].seq <= through {
		t.Fatalf("want an in-flight frame after mark %d", through)
	}
	last := frames[len(frames)-1]
	cut := map[string]int64{last.file: last.offset}
	tail := 1
	sim, err := vfs.NewSimulator(config)
	if err != nil {
		t.Fatal(err)
	}
	base := filepath.Join(v.Base, "source")
	err = filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(base, p)
		if rel == "." {
			return nil
		}
		parent := filepath.Dir(rel)
		if d.IsDir() {
			if err = sim.Mkdir(ctx, rel, 0o700); err != nil {
				return err
			}
			return sim.SyncDir(ctx, parent)
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		f, err := sim.Open(ctx, rel, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		keep := int64(len(raw))
		if c, ok := cut[filepath.Base(p)]; ok {
			keep = c
		}
		if _, err = f.WriteAt(ctx, raw[:keep], 0); err != nil {
			return err
		}
		if err = f.Sync(ctx); err != nil {
			return err
		}
		if _, err = f.WriteAt(ctx, raw[keep:], keep); err != nil {
			return err
		}
		return sim.SyncDir(ctx, parent)
	})
	if err != nil {
		t.Fatal(err)
	}
	return sim, tail
}

// startOn starts the volume with Reuse on and the journal on src.
func startOn(t *testing.T, v volume, src storage.Filesystem, reg *failpoint.Registry) (*node, error) {
	t.Helper()
	// A start with a registry is one that is cut there: it must not go on
	// with a rebuild (Trim off).
	return startOnWith(t, v, src, reg, func(n *node) { n.noFresh = reg != nil })
}

// startOnWith is startOn with a last change to the start's configuration.
func startOnWith(t *testing.T, v volume, src storage.Filesystem, reg *failpoint.Registry, change func(*node)) (*node, error) {
	t.Helper()
	n := attach(t, v, reg)
	change(n)
	if sim, ok := src.(*vfs.Simulator); ok {
		src = ownedSim{sim}
	}
	if src != nil {
		n.c.Source = src
	}
	n.v.Reuse = !n.reuseOff
	err := n.start(latestWorkspace(v.Base) + 1) // the number counts with Reuse off
	if err != nil {
		n.close()
		return nil, err
	}
	return n, nil
}

// ownedSim is a simulated source root owned by this process: the
// simulator reports UID 0, and the service admits a root only when it is
// owned by the store's owner (os.Getuid(); the root check of fsservice
// reservation.go), so without it the fixture ran only as root.
type ownedSim struct{ *vfs.Simulator }

func (o ownedSim) Stat(ctx context.Context, name string) (vfs.Info, error) {
	info, err := o.Simulator.Stat(ctx, name)
	info.UID, info.GID = uint32(os.Getuid()), uint32(os.Getgid())
	return info, err
}

// failAt returns a registry whose point fails the start.
func failAt(t *testing.T, p failpoint.Name) *failpoint.Registry {
	t.Helper()
	reg, ctl := failpoint.NewForTesting()
	if _, err := ctl.Enable(p, failpoint.Rule{Action: failpoint.ReturnError, Err: errors.New("power cut")}); err != nil {
		t.Fatal(err)
	}
	return reg
}

// TestRedoAfterUnsyncedTailDropped (J2, J3; plan section 4): the killed
// run leaves the frames after the mark written and not synced. A first
// start runs past J0 (or, in the second variant, through the redo commit
// P+1) and is cut; Simulator.Crash then drops every unsynced write. The
// next start must open and serve the model with those frames, which J0
// made durable. Variant before-j0: the crash comes before J0; the frames
// are lost and the volume opens without them (they were never
// acknowledged). All of it with Trim on (a floored record) and, since task
// gc5, with Trim off, where the redo commit P+1 would else name a frame that
// the power cut takes away. Variant fresh (Trim off): no kept store, so the
// start replays from genesis, and its commits name the frames as well.
func TestRedoAfterUnsyncedTailDropped(t *testing.T) {
	for _, name := range []string{"after-j0", "after-p1", "before-j0", "trim-off/after-j0", "trim-off/after-p1", "trim-off/before-j0", "trim-off/fresh"} {
		t.Run(name, func(t *testing.T) {
			c := midRun
			variant, off := strings.CutPrefix(name, "trim-off/")
			c.Trim = !off
			v, before, after := killedTrimReports(t, c)
			sim, tail := simSource(t, v)
			want := after
			if variant == "fresh" {
				freshWorkspace(t, v)
				variant = "after-j0"
			}
			switch variant {
			case "after-j0":
				if _, err := startOn(t, v, sim, failAt(t, failpoint.RecoverJournalSynced)); err == nil {
					t.Fatal("the cut start served")
				}
			case "after-p1":
				if _, err := startOn(t, v, sim, failAt(t, failpoint.RecoverServing)); err == nil {
					t.Fatal("the cut start served")
				}
			case "before-j0":
				want = before
			}
			sim.Crash()
			n, err := startOn(t, v, sim, nil)
			if err != nil {
				t.Fatalf("%d unsynced frames: the start after the crash refused: %v", tail, err)
			}
			defer n.close()
			got, err := n.snapshot()
			if err != nil {
				t.Fatal(err)
			}
			if d := diff(got, want); d != "" {
				t.Fatalf("after the crash: %s", d)
			}
			if st := n.service.Reuse(); st.Refused != "" {
				t.Fatalf("the kept store was refused: %+v", st)
			}
		})
	}
}

// startPaths are the ways a start without a floor reads the journal: with
// Reuse on over the kept record, over a kept record that startAnchor could
// not read (lateIndex), in an empty workspace, and after a refused reuse in
// a fresh one; and with Reuse off, always in an empty workspace.
var startPaths = []string{"kept", "unreadable", "empty", "fallback", "reuse-off"}

// lateIndex hides the index from the first reader that asks for its path,
// storage.KeptRecord in startAnchor, which then answers "not found". The
// recovery after it opens the index and reuses the store. In production a
// lock on index.db that times out once does the same. (A data root that
// never has a host path is refused by the recovery too, and rebuilt.)
type lateIndex struct {
	storage.Filesystem
	asked atomic.Int32
}

func (l *lateIndex) HostPath() string {
	if l.asked.Add(1) == 1 {
		return ""
	}
	return l.Filesystem.(interface{ HostPath() string }).HostPath()
}

// refuseReuse returns a registry that refuses the kept store at the end of
// its recovery, with its record intact and already moved to the journal end.
func refuseReuse(t *testing.T) *failpoint.Registry {
	t.Helper()
	reg, ctl := failpoint.NewForTesting()
	if _, err := ctl.Enable(failpoint.RecoverServing, failpoint.Rule{Action: failpoint.ReturnError, Err: storage.ErrReuseRefused}); err != nil {
		t.Fatal(err)
	}
	return reg
}

// TestStartSyncsBeforeItCommits (task gc5; P16 of
// docs/design/Torn-tail-repair.md): with Trim off, a start on each path
// commits after every frame it applies and is cut at the writer's first
// sync, which was the first sync of the killed run's last frame. A power cut
// then drops, or tears, whatever is unsynced. The next start must reuse the
// store, whose record names that frame, and serve the frame. A store built
// with Reuse off names no mark and is always rebuilt; the frame is there.
func TestStartSyncsBeforeItCommits(t *testing.T) {
	for _, path := range startPaths {
		for seed := range uint64(7) {
			t.Run(fmt.Sprintf("%s/seed-%d", path, seed), func(t *testing.T) {
				t.Parallel()
				c := midRun
				c.Trim = false
				v, _, after := killedTrimReports(t, c)
				loss := vfs.Config{} // Lose
				if seed > 0 {
					loss = vfs.Config{Seed: seed, DataLoss: vfs.Tear}
				}
				sim, _ := simSourceWith(t, v, loss)
				var reg *failpoint.Registry
				switch path {
				case "empty":
					freshWorkspace(t, v)
				case "fallback":
					reg = refuseReuse(t)
				}
				cut := errors.New("power cut")
				var late *lateIndex
				rebuilt := false
				_, err := startOnWith(t, v, sim, reg, func(n *node) {
					n.reuseOff = path == "reuse-off"
					// These two must reuse the store, not rebuild it.
					n.noFresh = path == "kept" || path == "unreadable"
					n.onFresh = func() { rebuilt = true }
					if path == "unreadable" {
						n.prepare = func(string) error {
							late = &lateIndex{Filesystem: n.c.Workspace.Data}
							n.c.Workspace.Data = late
							return nil
						}
					}
					// Below one command's frames, so a replay commits after each;
					// ten times it (the redo bound) still holds the suffix.
					n.c.Storage.IntervalBytes = 256
					n.c.Segment.Failpoint = func(stage string) error {
						if stage == "before-sync" {
							return cut
						}
						return nil
					}
				})
				if !errors.Is(err, cut) {
					t.Fatalf("the start was not cut at the writer's first sync: %v", err)
				}
				if rebuilt != (path == "fallback") {
					t.Fatalf("fixture: rebuilt %v on path %s", rebuilt, path)
				}
				if late != nil && late.asked.Load() < 2 {
					t.Fatal("fixture: the recovery did not open the hidden index")
				}
				sim.Crash()
				leaveWorkspace(t, v)
				n, err := startOn(t, v, sim, nil)
				if err != nil {
					t.Fatalf("the start after the power cut: %v", err)
				}
				defer n.close()
				if st := n.service.Reuse(); st.Reused != (path != "reuse-off") {
					t.Fatalf("the record is ahead of the journal: %+v", st)
				}
				got, err := n.snapshot()
				if err != nil {
					t.Fatal(err)
				}
				if d := diff(got, after); d != "" {
					t.Fatalf("after the power cut: %s", d)
				}
			})
		}
	}
}

// TestFallbackSyncsTheWholeJournal (task gc5): the rebuild after a refused
// reuse does not trust the refused record's mark: it syncs every segment,
// also those at or below that mark, before it replays.
func TestFallbackSyncsTheWholeJournal(t *testing.T) {
	c := midRun
	c.Trim = false
	v, _, after := killedTrimReports(t, c)
	src, err := vfs.NewOS(context.Background(), filepath.Join(v.Base, "source"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = src.Close() }()
	r := &recordingFS{Filesystem: src}
	atFresh := 0
	n, err := startOnWith(t, v, r, refuseReuse(t), func(n *node) {
		n.onFresh = func() { r.add("fresh"); atFresh++ }
	})
	if err != nil {
		t.Fatal(err)
	}
	defer n.close()
	if st := n.service.Reuse(); st.Fallbacks != 1 || atFresh != 1 {
		t.Fatalf("no fallback: %+v", st)
	}
	r.mu.Lock()
	log := slices.Clone(r.log)
	r.mu.Unlock()
	log = log[slices.Index(log, "fresh"):]
	read := slices.IndexFunc(log, func(s string) bool { return strings.HasPrefix(s, "read ") })
	if read < 0 {
		t.Fatalf("the rebuild read nothing: %v", log)
	}
	files := segmentFiles(t, v)
	if len(files) < 2 {
		t.Fatalf("fixture: %d segments", len(files))
	}
	for _, f := range files {
		if !slices.Contains(log[:read], "sync "+f.name) {
			t.Fatalf("%s not synced before the rebuild read the journal: %v", f.name, log[:read])
		}
	}
	if got, err := n.snapshot(); err != nil || diff(got, after) != "" {
		t.Fatalf("%v %s", err, diff(got, after))
	}
}

// TestDefaultStartOnlyAddsJ0 (task gc5): J0 and the truncate of the open
// segment to the size it has are the only changes of a start on the default
// path (Reuse off). Before the first read of a segment J0 syncs each segment
// once and then the directory; after it come the calls of a start before gc5:
// reads, and the writer's own sync of the open segment and the directory. The
// truncate comes before that sync (segment's logSize; ZFS then logs the size).
// Nothing in the journal changes, and the volume serves the same data.
func TestDefaultStartOnlyAddsJ0(t *testing.T) {
	c := midRun
	c.Reuse, c.Trim = false, false
	v, _, after := killedTrimReports(t, c)
	v.Reuse = false
	journal := filepath.Join(v.Base, "source")
	before := fileTree(t, journal)
	src, err := vfs.NewOS(context.Background(), journal)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = src.Close() }()
	r := &recordingFS{Filesystem: src}
	n, err := startOnWith(t, v, r, nil, func(n *node) { n.reuseOff = true })
	if err != nil {
		t.Fatal(err)
	}
	defer n.close()
	r.mu.Lock()
	log := slices.Clone(r.log)
	r.mu.Unlock()
	dir := "syncdir " + baseConfig().Stream.Directory()
	files := segmentFiles(t, v)
	var j0 []string
	for _, f := range files {
		j0 = append(j0, "sync "+f.name)
	}
	j0 = append(j0, dir)
	if len(files) < 2 || len(log) < len(j0) {
		t.Fatalf("fixture: %d segments, %d calls", len(files), len(log))
	}
	got := slices.Sorted(slices.Values(log[:len(files)]))
	if !slices.Equal(append(got, log[len(files)]), j0) {
		t.Fatalf("the start began with %v, want J0: %v", log[:len(j0)], j0)
	}
	rest := slices.DeleteFunc(log[len(j0):], func(s string) bool { return strings.HasPrefix(s, "read ") })
	open := files[len(files)-1].name
	if want := []string{"change truncate " + open, "sync " + open, dir}; !slices.Equal(rest, want) {
		t.Fatalf("after J0 the start did %v, want only the writer's %v", rest, want)
	}
	if err = sameTree(before, fileTree(t, journal)); err != nil {
		t.Fatal(err)
	}
	if got, err := n.snapshot(); err != nil || diff(got, after) != "" {
		t.Fatalf("%v %s", err, diff(got, after))
	}
}

// TestFailedJ0RefusesTheStart: a failed J0 refuses the start in every mode,
// before a frame is read, and changes nothing in the journal; the next start
// serves.
func TestFailedJ0RefusesTheStart(t *testing.T) {
	for _, m := range []struct {
		name        string
		reuse, trim bool
	}{{"plain", false, false}, {"reuse", true, false}, {"trim", true, true}} {
		t.Run(m.name, func(t *testing.T) {
			c := midRun
			c.Trim = m.trim
			v, _, after := killedTrimReports(t, c)
			v.Trim = m.trim
			journal := filepath.Join(v.Base, "source")
			before := fileTree(t, journal)
			src, err := vfs.NewOS(context.Background(), journal)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = src.Close() }()
			r := &recordingFS{Filesystem: src, syncErr: syscall.EIO}
			off := func(n *node) { n.reuseOff = !m.reuse }
			if _, err = startOnWith(t, v, r, nil, off); !errors.Is(err, syscall.EIO) || !errors.Is(err, fsapi.IO) {
				t.Fatalf("start with a failing sync: %v", err)
			}
			for _, s := range r.log {
				if strings.HasPrefix(s, "read ") || strings.HasPrefix(s, "change ") {
					t.Fatalf("the refused start went on: %v", r.log)
				}
			}
			if err = sameTree(before, fileTree(t, journal)); err != nil {
				t.Fatal(err)
			}
			n, err := startOnWith(t, v, nil, nil, off)
			if err != nil {
				t.Fatal(err)
			}
			defer n.close()
			if got, err := n.snapshot(); err != nil || diff(got, after) != "" {
				t.Fatalf("%v %s", err, diff(got, after))
			}
		})
	}
}

// leaveWorkspace copies the latest workspace to the next one. A start that
// fails after its recovery leaves the index open, and locked, until its
// process ends; the copy is what a start in a new process finds.
func leaveWorkspace(t *testing.T, v volume) {
	t.Helper()
	k := latestWorkspace(v.Base)
	from, to := workspaceDir(v.Base, k), workspaceDir(v.Base, k+1)
	err := filepath.WalkDir(from, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(from, p)
		if err != nil {
			return err
		}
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
}

// freshWorkspace makes the next workspace, with empty roots.
func freshWorkspace(t *testing.T, v volume) {
	t.Helper()
	dir := workspaceDir(v.Base, latestWorkspace(v.Base)+1)
	for _, d := range []string{dir, filepath.Join(dir, "data"), filepath.Join(dir, "journal"), filepath.Join(dir, "progress")} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
}

// recordingFS logs the journal calls of a start: syncs of segment files,
// directory syncs and read opens of segment files.
type recordingFS struct {
	storage.Filesystem
	mu  sync.Mutex
	log []string
	// syncErr, when set, is what every file sync returns.
	syncErr error
}

func (r *recordingFS) add(s string) {
	r.mu.Lock()
	r.log = append(r.log, s)
	r.mu.Unlock()
}

func (r *recordingFS) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	f, err := r.Filesystem.Open(ctx, name, flag, perm)
	if err != nil {
		return nil, err
	}
	if strings.HasSuffix(name, ".hfj") && flag&(os.O_WRONLY|os.O_RDWR) == 0 {
		r.add("read " + filepath.Base(name))
	}
	if flag&(os.O_CREATE|os.O_TRUNC) != 0 {
		r.add("change open " + name)
	}
	return &recordingFile{File: f, r: r, name: filepath.Base(name)}, nil
}

// The calls that change the journal are logged as "change ...".
func (r *recordingFS) Rename(ctx context.Context, from, to string) error {
	r.add("change rename " + from)
	return r.Filesystem.Rename(ctx, from, to)
}

func (r *recordingFS) Unlink(ctx context.Context, name string) error {
	r.add("change unlink " + name)
	return r.Filesystem.Unlink(ctx, name)
}

func (r *recordingFS) Mkdir(ctx context.Context, name string, perm fs.FileMode) error {
	r.add("change mkdir " + name)
	return r.Filesystem.Mkdir(ctx, name, perm)
}

func (f *recordingFile) WriteAt(ctx context.Context, p []byte, off int64) (int, error) {
	f.r.add("change write " + f.name)
	return f.File.WriteAt(ctx, p, off)
}

func (f *recordingFile) Truncate(ctx context.Context, size int64) error {
	f.r.add("change truncate " + f.name)
	return f.File.Truncate(ctx, size)
}

func (r *recordingFS) SyncDir(ctx context.Context, name string) error {
	r.add("syncdir " + name)
	return r.Filesystem.SyncDir(ctx, name)
}

type recordingFile struct {
	vfs.File
	r    *recordingFS
	name string
}

func (f *recordingFile) Sync(ctx context.Context) error {
	f.r.add("sync " + f.name)
	if f.r.syncErr != nil {
		return f.r.syncErr
	}
	return f.File.Sync(ctx)
}

// TestRedoSyncsTheJournalFirst (J1): at a Reuse start, with a floor or
// without, J0's syncs (every segment after the mark, then the journal
// directory) come before the first read of a segment file, and before
// recover.journal-synced.
func TestRedoSyncsTheJournalFirst(t *testing.T) {
	for _, trim := range []bool{true, false} {
		t.Run(fmt.Sprintf("trim-%v", trim), func(t *testing.T) {
			c := midRun
			c.Trim = trim
			redoSyncsTheJournalFirst(t, c)
		})
	}
}

func redoSyncsTheJournalFirst(t *testing.T, c crashCase) {
	v, _, after := killedTrimReports(t, c)
	frames, rec := sourceFrames(t, v)
	through := storage.MarkSequence(rec.record.Through)
	var suffix []string
	for _, f := range frames {
		if f.seq > through && !slices.Contains(suffix, f.file) {
			suffix = append(suffix, f.file)
		}
	}
	src, err := vfs.NewOS(context.Background(), filepath.Join(v.Base, "source"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = src.Close() }()
	r := &recordingFS{Filesystem: src}
	reg, ctl := failpoint.NewForTesting()
	at, err := ctl.Enable(failpoint.RecoverJournalSynced, failpoint.Rule{Action: failpoint.Block, Nth: 1})
	if err != nil {
		t.Fatal(err)
	}
	go func() { <-at.Triggered(); r.add("journal-synced"); at.Release() }()
	n, err := startOn(t, v, r, reg)
	if err != nil {
		t.Fatal(err)
	}
	defer n.close()
	if got, err := n.snapshot(); err != nil || diff(got, after) != "" {
		t.Fatalf("%v %s", err, diff(got, after))
	}
	r.mu.Lock()
	log := slices.Clone(r.log)
	r.mu.Unlock()
	point := slices.Index(log, "journal-synced")
	firstRead := slices.IndexFunc(log, func(s string) bool { return strings.HasPrefix(s, "read ") })
	if point < 0 || firstRead < point {
		t.Fatalf("a segment was read before J0 (point at %d, first read at %d): %v", point, firstRead, log[:min(len(log), 12)])
	}
	j0 := log[:point]
	for _, f := range suffix {
		if !slices.Contains(j0, "sync "+f) {
			t.Fatalf("suffix segment %s not synced by J0: %v", f, j0)
		}
	}
	dir := slices.IndexFunc(j0, func(s string) bool { return strings.HasPrefix(s, "syncdir ") })
	last := 0
	for i, s := range j0 {
		if strings.HasPrefix(s, "sync ") {
			last = i
		}
	}
	if dir < last {
		t.Fatalf("the directory sync came before a segment sync: %v", j0)
	}
}
