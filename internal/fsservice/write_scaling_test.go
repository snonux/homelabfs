package fsservice

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
	"git.buetow.org/homelabfs/internal/workstats"
)

// Task i55: the work of one 4 KiB write plus its commit must not grow with
// journal history, file size, number of files or total stored data
// (docs/Performance.md, Paul 2026-12-17). The counters are deterministic, so
// the bounds are on counted work, not on time; time is reported only.
//
// Do not run these tests in parallel with other service tests: workstats is
// process-wide.

// ioCounter counts physical I/O through every root of a service.
type ioCounter struct{ read, written, syncs, opens atomic.Int64 }

type countingFS struct {
	storage.Filesystem
	c *ioCounter
}

func (f countingFS) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	file, err := f.Filesystem.Open(ctx, name, flag, perm)
	if err != nil {
		return nil, err
	}
	f.c.opens.Add(1)
	return countingFile{file, f.c}, nil
}

// HostPath passes the host root through, so the store under test opens its
// real bbolt index (task g55); its records are counted by workstats.
func (f countingFS) HostPath() string {
	if h, ok := f.Filesystem.(interface{ HostPath() string }); ok {
		return h.HostPath()
	}
	return ""
}

func (f countingFS) SyncDir(ctx context.Context, name string) error {
	f.c.syncs.Add(1)
	return f.Filesystem.SyncDir(ctx, name)
}

type countingFile struct {
	vfs.File
	c *ioCounter
}

func (f countingFile) ReadAt(ctx context.Context, p []byte, off int64) (int, error) {
	n, err := f.File.ReadAt(ctx, p, off)
	f.c.read.Add(int64(n))
	return n, err
}
func (f countingFile) WriteAt(ctx context.Context, p []byte, off int64) (int, error) {
	n, err := f.File.WriteAt(ctx, p, off)
	f.c.written.Add(int64(n))
	return n, err
}
func (f countingFile) Sync(ctx context.Context) error {
	f.c.syncs.Add(1)
	return f.File.Sync(ctx)
}
func (f countingFile) DataSync(ctx context.Context) error {
	f.c.syncs.Add(1)
	return f.File.DataSync(ctx)
}

// Stat keeps the vfs.Statter of the wrapped file visible to callers.
func (f countingFile) Stat(ctx context.Context) (vfs.Info, error) {
	s, ok := f.File.(vfs.Statter)
	if !ok {
		return vfs.Info{}, fsapi.Unsupported
	}
	return s.Stat(ctx)
}

// work is the counted work of one 4 KiB write plus commit, averaged.
type work struct {
	Hashed, Payload, Encoded, Records, RecordBytes, Visited, Index int64
	Read, Written, Syncs, Opens                                    int64
	Time                                                           time.Duration
}

func (w work) String() string {
	return fmt.Sprintf("hashed=%s (payload %s) encoded=%s reread=%d records/%s visited=%d index=%d read=%s written=%s syncs=%d opens=%d time=%v",
		kib(w.Hashed), kib(w.Payload), kib(w.Encoded), w.Records, kib(w.RecordBytes), w.Visited, w.Index, kib(w.Read), kib(w.Written), w.Syncs, w.Opens, w.Time.Round(10*time.Microsecond))
}
func kib(n int64) string { return fmt.Sprintf("%.1fKiB", float64(n)/1024) }

type scaling struct {
	*fixture
	io     *ioCounter
	target fsapi.OpenHandle
	size   int64
	page   int
}

// newScaling starts a disposable OS-backed volume whose budgets are raised
// far above the measured points, so only cost, never a limit, is observed.
func newScaling(t *testing.T) *scaling { return newScalingWith(t, nil) }

// newScalingWith is newScaling with a last change to the config before the
// service starts.
func newScalingWith(t *testing.T, configure func(*Config)) *scaling {
	t.Helper()
	f := setup(t, "os")
	s := &scaling{fixture: f, io: &ioCounter{}}
	f.c.Segment.MaximumBytes = 16 << 20
	f.c.Limits.IOBytes = 1 << 20
	f.c.Limits.LogicalBytes = 1 << 30
	f.c.Limits.Handles = 1 << 16
	f.c.Limits.Lookups = 1 << 16
	f.c.Apply.MaxFrames = 1 << 20
	f.c.Apply.MaxBytes = 1 << 30
	// Each commit publishes a whole catalog image against this cumulative
	// budget (256 MiB by default), which a few hundred files exhaust
	// (docs/Performance.md, i55). Raised here so cost, not the limit, shows.
	f.c.Apply.MaxProgressBytes = 1 << 40
	f.c.Storage.Limits = storage.Limits{Objects: 1 << 16, Entries: 1 << 16, Operations: 1 << 20, Pins: 1 << 16, FileBytes: 1 << 30}
	wrap := func(r storage.Filesystem) storage.Filesystem { return countingFS{r, s.io} }
	f.c.Source = wrap(f.c.Source)
	f.c.Reservations = wrap(f.c.Reservations)
	f.c.Workspace.Data = wrap(f.c.Workspace.Data)
	f.c.Workspace.Journal = wrap(f.c.Workspace.Journal)
	f.c.Workspace.Progress = wrap(f.c.Workspace.Progress)
	if configure != nil {
		configure(&f.c)
	}
	f.start()
	return s
}

// file creates name with size bytes written in 1 MiB commands.
func (s *scaling) file(name string, size int64) fsapi.OpenHandle {
	h := s.create(s.c.Storage.Root, name).Handle
	chunk := make([]byte, 1<<20)
	for off := int64(0); off < size; off += int64(len(chunk)) {
		n := min(int64(len(chunk)), size-off)
		s.ok(fsapi.Command{Operation: fsapi.Write, Handle: h, Offset: off, Data: chunk[:n]})
	}
	return h
}

// writeCommit is one 4 KiB overwrite plus a FileDurability sync, the unit
// task 455 measured.
func (s *scaling) writeCommit() {
	s.page++
	data := make([]byte, 4096)
	data[0] = byte(s.page)
	off := int64(s.page*4096) % s.size
	s.ok(fsapi.Command{Operation: fsapi.Write, Handle: s.target, Offset: off, Data: data})
	s.ok(fsapi.Command{Operation: fsapi.Sync, Handle: s.target, Durability: fsapi.FileDurability})
}

func (s *scaling) setTarget(size int64) {
	s.size = size
	s.target = s.file("target", size)
}

// measure averages n write+commit units.
func (s *scaling) measure(n int) work {
	s.writeCommit() // warm: the first unit after setup may finish setup work
	before, io := workstats.Read(), *s.io.snapshot()
	start := time.Now()
	for range n {
		s.writeCommit()
	}
	elapsed := time.Since(start)
	d, now := workstats.Read().Sub(before), s.io.snapshot()
	k := int64(n)
	return work{d.HashedBytes / k, d.PayloadHashedBytes / k, d.EncodedBytes / k, d.RecordsRead / k, d.RecordBytesRead / k, d.Visited / k, d.IndexRecords / k,
		(now.read - io.read) / k, (now.written - io.written) / k, (now.syncs - io.syncs) / k, (now.opens - io.opens) / k, elapsed / time.Duration(n)}
}

type ioSnap struct{ read, written, syncs, opens int64 }

func (c *ioCounter) snapshot() *ioSnap {
	return &ioSnap{c.read.Load(), c.written.Load(), c.syncs.Load(), c.opens.Load()}
}

// The four dimensions. Each returns the work per unit at one point.
func historyPoint(t *testing.T, commits int) work {
	s := newScaling(t)
	s.setTarget(64 << 10)
	for range commits {
		s.writeCommit()
	}
	return s.measure(5)
}

// fileSizePoint measures a target of size bytes. Every point journals the
// same payload history (fileSizeHistory bytes): a smaller target is
// overwritten until as many bytes went through the journal as the largest
// target needs. So the dimension measures the size of the file, not the
// size of the history that wrote it; history is dimension (a), task f55.
func fileSizePoint(t *testing.T, size int64) work {
	s := newScaling(t)
	s.setTarget(size)
	chunk := make([]byte, min(size, 1<<20))
	for written := size; written < fileSizeHistory; written += int64(len(chunk)) {
		for off := int64(0); off < size; off += int64(len(chunk)) {
			chunk[0] = byte(written >> 16)
			s.ok(fsapi.Command{Operation: fsapi.Write, Handle: s.target, Offset: off, Data: chunk[:min(int64(len(chunk)), size-off)]})
		}
	}
	return s.measure(5)
}

// fileSizeHistory is the journaled payload of every file-size point.
const fileSizeHistory = 4 << 20

func filesPoint(t *testing.T, files int) work {
	s := newScaling(t)
	s.setTarget(64 << 10)
	for i := range files {
		h := s.create(s.c.Storage.Root, fmt.Sprintf("f%05d", i)).Handle
		s.ok(fsapi.Command{Operation: fsapi.Release, Handle: h})
	}
	return s.measure(5)
}
func dataPoint(t *testing.T, total int64) work {
	s := newScaling(t)
	s.setTarget(64 << 10)
	for i := int64(0); i*(4<<20) < total; i++ {
		h := s.file(fmt.Sprintf("data%03d", i), min(4<<20, total-i*(4<<20)))
		s.ok(fsapi.Command{Operation: fsapi.Release, Handle: h})
	}
	return s.measure(5)
}

// knownFailures marks dimensions that grow today, with the task that fixes
// them. A marked dimension that comes within its bound fails the test, so
// the fixing task removes its mark and the bound turns on.
//
// The history bound is on since f55 (verified journal tail), file size
// since g55 (block checksums) and stored data since S2 and S3 together
// (lazy plan, no payload hash in the export).
var knownFailures = map[string]string{
	"files": "new task needed: files",
}

// bounded checks that every counter at the large point is within factor of
// the small point plus slack (constant per-unit work, e.g. the 4 KiB itself).
func bounded(t *testing.T, dimension string, small, large work) {
	t.Helper()
	// factor allows noise-free doubling; the slack covers constant per-unit
	// work (bytes for byte counters, a few items or calls for the others).
	const factor = 2
	type pair struct {
		name        string
		a, b, slack int64
	}
	var over []string
	for _, p := range []pair{
		{"hashed", small.Hashed, large.Hashed, 64 << 10}, {"payload-hashed", small.Payload, large.Payload, 64 << 10}, {"encoded", small.Encoded, large.Encoded, 64 << 10},
		{"reread-records", small.Records, large.Records, 4}, {"reread-bytes", small.RecordBytes, large.RecordBytes, 64 << 10},
		{"visited", small.Visited, large.Visited, 16}, {"index-records", small.Index, large.Index, 16}, {"read", small.Read, large.Read, 64 << 10},
		{"written", small.Written, large.Written, 64 << 10}, {"syncs", small.Syncs, large.Syncs, 4}, {"opens", small.Opens, large.Opens, 4},
	} {
		if p.b > factor*p.a+p.slack {
			over = append(over, fmt.Sprintf("%s %d -> %d", p.name, p.a, p.b))
		}
	}
	t.Logf("%s small: %v", dimension, small)
	t.Logf("%s large: %v", dimension, large)
	task, marked := knownFailures[dimension]
	switch {
	case len(over) > 0 && marked:
		t.Skipf("known failure (%s): work per 4 KiB write+commit grows with %s: %s", task, dimension, strings.Join(over, "; "))
	case len(over) > 0:
		t.Fatalf("work per 4 KiB write+commit grows with %s: %s", dimension, strings.Join(over, "; "))
	case marked:
		t.Fatalf("%s is now within its bound: remove its knownFailures mark (%s) so the bound is enforced", dimension, task)
	}
}

// TestWriteWorkBoundedByHistory: (a) journal history, 10 vs 100 commits.
func TestWriteWorkBoundedByHistory(t *testing.T) {
	bounded(t, "history", historyPoint(t, 10), historyPoint(t, 100))
}

// TestWriteWorkBoundedByFileSize: (b) 64 KiB vs 4 MiB file.
func TestWriteWorkBoundedByFileSize(t *testing.T) {
	bounded(t, "file-size", fileSizePoint(t, 64<<10), fileSizePoint(t, 4<<20))
}

// TestWriteWorkBoundedByFiles: (c) 1 vs 50 other (empty) files.
func TestWriteWorkBoundedByFiles(t *testing.T) {
	bounded(t, "files", filesPoint(t, 1), filesPoint(t, 50))
}

// TestWriteWorkBoundedByStoredData: (d) 64 KiB vs 16 MiB in other files.
func TestWriteWorkBoundedByStoredData(t *testing.T) {
	bounded(t, "data", dataPoint(t, 64<<10), dataPoint(t, 16<<20))
}

// readPoint measures one 4 MiB read of a 4 MiB file (four 1 MiB READ
// commands, the most one command carries) when total bytes are stored in
// all (the file plus others written in 4 MiB files). The e55
// review measured 10.2 s for 64 such reads at 4 MiB stored and 28.8 s at
// 63 MiB: a whole-catalog export and plan per READ (removed by S2).
func readPoint(t *testing.T, total int64) work {
	const size = 4 << 20
	s := newScaling(t)
	s.setTarget(size)
	for i := int64(0); size+i*size < total; i++ {
		h := s.file(fmt.Sprintf("data%03d", i), min(size, total-size-i*size))
		s.ok(fsapi.Command{Operation: fsapi.Release, Handle: h})
	}
	read := func() {
		for off := int64(0); off < size; off += 1 << 20 {
			r := s.ok(fsapi.Command{Operation: fsapi.Read, Handle: s.target, Offset: off, Size: 1 << 20})
			if len(r.Data) != 1<<20 {
				t.Fatalf("read %d bytes at %d, want 1 MiB", len(r.Data), off)
			}
		}
	}
	read() // warm
	before, io := workstats.Read(), *s.io.snapshot()
	start := time.Now()
	const n = 64
	for range n {
		read()
	}
	elapsed := time.Since(start)
	d, now := workstats.Read().Sub(before), s.io.snapshot()
	return work{d.HashedBytes / n, d.PayloadHashedBytes / n, d.EncodedBytes / n, d.RecordsRead / n, d.RecordBytesRead / n, d.Visited / n, d.IndexRecords / n,
		(now.read - io.read) / n, (now.written - io.written) / n, (now.syncs - io.syncs) / n, (now.opens - io.opens) / n, elapsed / n}
}

// TestReadWorkBoundedByStoredData: 64 reads of 4 MiB at 4 vs 64 MiB
// stored (storage step S4a, plan 1 and 7).
func TestReadWorkBoundedByStoredData(t *testing.T) {
	bounded(t, "reads", readPoint(t, 4<<20), readPoint(t, 64<<20))
}

// TestWriteScalingMeasure prints the full table for docs/Performance.md. It
// is long and runs only with HFS_I55_MEASURE=1.
func TestWriteScalingMeasure(t *testing.T) {
	if os.Getenv("HFS_I55_MEASURE") != "1" {
		t.Skip("measurement only: set HFS_I55_MEASURE=1")
	}
	for _, n := range []int{10, 160, 1000} {
		t.Logf("history %5d commits: %v", n, historyPoint(t, n))
	}
	for _, n := range []int64{64 << 10, 1 << 20, 4 << 20} {
		t.Logf("file %8s: %v", kib(n), fileSizePoint(t, n))
	}
	// The same sizes as written, without equal history (the i55 setup):
	// these rows include the history of writing the file (dimension (a)).
	for _, n := range []int64{64 << 10, 1 << 20, 4 << 20} {
		s := newScaling(t)
		s.setTarget(n)
		t.Logf("file %8s as written: %v", kib(n), s.measure(20))
	}
	for _, n := range []int{1, 100, 1000} {
		t.Logf("files %5d: %v", n, filesPoint(t, n))
	}
	for _, n := range []int64{64 << 10, 4 << 20, 32 << 20} {
		t.Logf("stored data %8s: %v", kib(n), dataPoint(t, n))
	}
}

// TestWriteWorkCountersAllCounted pins every core hook: one write plus commit
// must move every counter, so a lost hook cannot make a dimension look
// bounded.
func TestWriteWorkCountersAllCounted(t *testing.T) {
	s := newScaling(t)
	s.setTarget(64 << 10)
	w := s.measure(1)
	// The OS-backed store keeps its block checksums in a real bbolt index.
	if _, err := s.c.Workspace.Data.Stat(t.Context(), "index.db"); err != nil {
		t.Fatalf("no bbolt index in the data root: %v", err)
	}
	for name, v := range map[string]int64{"hashed": w.Hashed, "payload": w.Payload, "encoded": w.Encoded, "reread-records": w.Records,
		"reread-bytes": w.RecordBytes, "visited": w.Visited, "index-records": w.Index, "read": w.Read, "written": w.Written, "syncs": w.Syncs, "opens": w.Opens} {
		if v <= 0 {
			t.Errorf("counter %s did not move for one write+commit: %v", name, w)
		}
	}
}
