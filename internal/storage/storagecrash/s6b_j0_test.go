package storagecrash

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/apply"
	"git.buetow.org/homelabfs/internal/failpoint"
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
// script's model: before the in-flight op, and with it applied.
func killedTrimReports(t *testing.T, c crashCase) (v volume, before, after map[string][]byte) {
	t.Helper()
	v = format(t, t.TempDir())
	v.Reuse, v.Trim = true, true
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
	ref := apply.FrameOf(anchor)
	opts := segment.RecoveryOptions{PreviousSeal: &ref, Trimmed: true}
	pos := ref.Position
	pos.Sequence++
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
	sim, err := vfs.NewSimulator(vfs.Config{})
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
	n := attach(t, v, reg)
	if sim, ok := src.(*vfs.Simulator); ok {
		src = ownedSim{sim}
	}
	if src != nil {
		n.c.Source = src
	}
	n.v.Reuse = true
	err := n.start(0)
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
// acknowledged).
func TestRedoAfterUnsyncedTailDropped(t *testing.T) {
	for _, variant := range []string{"after-j0", "after-p1", "before-j0"} {
		t.Run(variant, func(t *testing.T) {
			v, before, after := killedTrimReports(t, midRun)
			sim, tail := simSource(t, v)
			want := after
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
		})
	}
}

// recordingFS logs the journal calls of a start: syncs of segment files,
// directory syncs and read opens of segment files.
type recordingFS struct {
	storage.Filesystem
	mu  sync.Mutex
	log []string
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
	return &recordingFile{File: f, r: r, name: filepath.Base(name)}, nil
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
	return f.File.Sync(ctx)
}

// TestRedoSyncsTheJournalFirst (J1): at a floored start, J0's syncs (every
// segment after the mark, then the journal directory) come before the
// first read of a segment file, and before recover.journal-synced.
func TestRedoSyncsTheJournalFirst(t *testing.T) {
	v, _, after := killedTrimReports(t, midRun)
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
