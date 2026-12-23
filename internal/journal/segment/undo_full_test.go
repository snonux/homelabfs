package segment

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

const (
	zfsRecord = 128 << 10
	zfsTXG    = 5 * time.Second
)

// zfsFull behaves as a full ZFS dataset did on FreeBSD 15.1 (2026-12-23):
//
//  1. A write of more than one record fails with EDQUOT and says 0 bytes, but
//     the records that still had room are in the file.
//  2. A truncate shortens the file and still returns EDQUOT, also when there
//     was nothing to cut. It is then not in the intent log.
//  3. An fsync returns nil. It commits the logged writes and truncates of the
//     file, so after a power loss such a cut is gone and the half frame back.
//  4. Every 5 s the transaction group makes all of it durable, and the space
//     that a cut freed counts from then on.
//
// The simulator below holds what a process sees; disk and log hold what a
// power loss leaves. That the fsync commits the half frame's writes follows
// from the ZFS source and fits measurement 3; 1, 2 and 4 are measured.
type zfsFull struct {
	*vfs.Simulator
	mu        sync.Mutex
	quota     bool
	room      int // records that may still be written while quota is on
	freed     int
	group     time.Time // when the last transaction group was written
	files     map[string]*zfsState
	life      int // counts power losses; files opened before one are dead
	truncates int
	maximum   uint64        // of the segments, if not bigOptions'
	hang      chan struct{} // if set, a truncate waits for it: a suspended pool
	lines     []string      // what the writers logged
}

type zfsState struct {
	disk            []byte
	logged, durable []zfsOp // since the last group; durable ones are fsynced
}

// zfsOp is a write, or a truncate to off if data is nil.
type zfsOp struct {
	off  int64
	data []byte
}

type zfsFile struct {
	vfs.File
	z    *zfsFull
	s    *zfsState
	life int
}

func newZFSFull(t *testing.T, s Stream) *zfsFull {
	return &zfsFull{Simulator: simulator(t, vfs.Config{}, s), files: map[string]*zfsState{}, group: time.Now()}
}

func (z *zfsFull) Open(ctx context.Context, name string, flags int, mode fs.FileMode) (vfs.File, error) {
	f, err := z.Simulator.Open(ctx, name, flags, mode)
	if err != nil {
		return nil, err
	}
	z.mu.Lock()
	defer z.mu.Unlock()
	if z.files[name] == nil {
		z.files[name] = &zfsState{}
	}
	return &zfsFile{f, z, z.files[name], z.life}, nil
}

// Rename and Unlink are durable at once, unlike on ZFS, where the log orders
// them; the cases here need only that a file keeps its records and that a new
// file of the same name does not get them.
func (z *zfsFull) Rename(ctx context.Context, from, to string) error {
	z.mu.Lock()
	defer z.mu.Unlock()
	if err := z.Simulator.Rename(ctx, from, to); err != nil {
		return err
	}
	z.files[to] = z.files[from]
	delete(z.files, from)
	return nil
}

func (z *zfsFull) Unlink(ctx context.Context, name string) error {
	z.mu.Lock()
	defer z.mu.Unlock()
	delete(z.files, name)
	return z.Simulator.Unlink(ctx, name)
}

func (z *zfsFull) logf(format string, args ...any) {
	z.mu.Lock()
	defer z.mu.Unlock()
	z.lines = append(z.lines, fmt.Sprintf(format, args...))
}

// contents is what a process reads of name.
func (z *zfsFull) contents(name string) []byte {
	f, err := z.Simulator.Open(context.Background(), name, os.O_RDONLY, 0)
	if err != nil {
		panic(err)
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.NewSectionReader(readerAt{f}, 0, 1<<30))
	if err != nil {
		panic(err)
	}
	return data
}

type readerAt struct{ f vfs.File }

func (r readerAt) ReadAt(p []byte, off int64) (int, error) {
	return r.f.ReadAt(context.Background(), p, off)
}

// writeGroup writes the open transaction group. Callers hold z.mu.
func (z *zfsFull) writeGroup() {
	for name, s := range z.files {
		s.disk, s.logged, s.durable = z.contents(name), nil, nil
	}
	z.room, z.freed, z.group = z.room+z.freed, 0, time.Now()
}

// enter starts an operation of f: it fails after a power loss, and a group
// that is due is written first.
func (f *zfsFile) enter() (leave func(), err error) {
	f.z.mu.Lock()
	if f.life != f.z.life {
		f.z.mu.Unlock()
		return nil, syscall.EIO
	}
	if time.Since(f.z.group) >= zfsTXG {
		f.z.writeGroup()
	}
	return f.z.mu.Unlock, nil
}

func (f *zfsFile) WriteAt(ctx context.Context, p []byte, off int64) (int, error) {
	leave, err := f.enter()
	if err != nil {
		return 0, err
	}
	defer leave()
	for done := 0; done < len(p); {
		n := min(len(p)-done, int(zfsRecord-(off+int64(done))%zfsRecord))
		if f.z.quota {
			if f.z.room == 0 {
				return 0, syscall.EDQUOT
			}
			f.z.room--
		}
		if _, err := f.File.WriteAt(ctx, p[done:done+n], off+int64(done)); err != nil {
			return 0, err
		}
		f.s.logged = append(f.s.logged, zfsOp{off + int64(done), bytes.Clone(p[done : done+n])})
		done += n
	}
	return len(p), nil
}

func (f *zfsFile) Truncate(ctx context.Context, size int64) error {
	if f.z.hang != nil {
		<-f.z.hang
	}
	leave, err := f.enter()
	if err != nil {
		return err
	}
	defer leave()
	f.z.truncates++
	buf := make([]byte, zfsRecord)
	for off := size; ; off += zfsRecord { // count the records that go
		n, _ := f.ReadAt(ctx, buf, off)
		if n == 0 {
			break
		}
		f.z.freed++
	}
	if err := f.File.Truncate(ctx, size); err != nil {
		return err
	}
	if f.z.quota && f.z.room == 0 {
		return syscall.EDQUOT
	}
	f.s.logged = append(f.s.logged, zfsOp{off: size})
	return nil
}

func (f *zfsFile) Sync(context.Context) error {
	leave, err := f.enter()
	if err != nil {
		return err
	}
	defer leave()
	f.s.durable, f.s.logged = append(f.s.durable, f.s.logged...), nil
	return nil
}

// powerLoss leaves each file as its last group, with the log replayed.
func (z *zfsFull) powerLoss(t *testing.T) {
	t.Helper()
	z.mu.Lock()
	defer z.mu.Unlock()
	if time.Since(z.group) >= zfsTXG {
		z.writeGroup()
	}
	z.life++
	for name, s := range z.files {
		for _, op := range s.durable {
			if end := op.off + int64(len(op.data)); op.data == nil {
				s.disk = s.disk[:min(op.off, int64(len(s.disk)))]
			} else if grow := end - int64(len(s.disk)); grow > 0 {
				s.disk = append(s.disk, make([]byte, grow)...)
			}
			copy(s.disk[op.off:], op.data)
		}
		s.logged, s.durable = nil, nil
		ctx := context.Background()
		f, err := z.Simulator.Open(ctx, name, os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, werr := f.WriteAt(ctx, s.disk, 0)
		if err = errors.Join(werr, f.Truncate(ctx, int64(len(s.disk))), f.Close()); err != nil {
			t.Fatal(err)
		}
	}
}

func (z *zfsFull) setQuota(on bool, room int) {
	z.mu.Lock()
	defer z.mu.Unlock()
	z.quota, z.room = on, room
}

// noise is n bytes that do not compress.
func noise(n int) []byte {
	data := make([]byte, n)
	rng := rand.New(rand.NewPCG(uint64(n), 1))
	for i := range data {
		data[i] = byte(rng.Uint32())
	}
	return data
}

// bigRecord is a file write of n bytes.
func bigRecord(s Stream, n int) record.Record {
	object := record.ObjectID{Home: s.Volume, Allocation: id(8)}
	selected := []record.ObjectEdit{{Object: object, ExpectedRevision: 1, After: record.Metadata{Revision: 2, Type: 1, Mode: 0o600, Size: uint64(n), Nlink: 1}}}
	r := testRecord(s)
	r.Payload = record.Mutation{
		Intent: record.Intent{Kind: 8, Arguments: record.Write{Object: object, Data: noise(n)}, SelectedMetadata: selected},
		Redo:   record.Redo{Objects: selected},
	}
	return r
}

func bigOptions(s Stream, from byte) Options {
	o := testOptionsFrom(s, from)
	o.MaximumBytes = 8 << 20
	return o
}

// options are bigOptions with what the case set in z.
func (z *zfsFull) options(s Stream, from byte) Options {
	o := bigOptions(s, from)
	o.Logf = z.logf
	if z.maximum != 0 {
		o.MaximumBytes = z.maximum
	}
	return o
}

// fullWriter appends one record, then fails a frame of 512 KiB with room for
// that many records. onDisk writes a transaction group between that write and
// its undo, so that the disk holds the half frame.
func fullWriter(t *testing.T, z *zfsFull, s Stream, room int, onDisk bool) (w *Writer, before []Entry, err error) {
	t.Helper()
	o := z.options(s, 10)
	o.Failpoint = func(stage string) error {
		if stage == "before-undo" && onDisk {
			z.mu.Lock()
			z.writeGroup()
			z.mu.Unlock()
		}
		return nil
	}
	w = mustWriter(t, z, s, o)
	mustAppend(t, w, s)
	before = readAll(t, z, s)
	z.setQuota(true, room)
	_, err = w.Append(context.Background(), bigRecord(s, 512<<10))
	if !errors.Is(err, syscall.EDQUOT) {
		t.Fatalf("append: %v, want EDQUOT", err)
	}
	return w, before, err
}

func requireOpens(t *testing.T, z *zfsFull, s Stream, before []Entry) {
	t.Helper()
	z.setQuota(false, 0)
	requireGoesOn(t, z, s, before)
}

// TestFullUndoGoesByTheFile (2): the truncate returned EDQUOT and did its
// work, so the undo is no failure. The caller, readers of the writer's state
// and a stop do not wait for the repetition.
func TestFullUndoGoesByTheFile(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := testStream(1)
		z := newZFSFull(t, s)
		start := time.Now()
		w, before, err := fullWriter(t, z, s, 3, false)
		if strings.Contains(err.Error(), "undo of") {
			t.Errorf("the file is right, and the error blames the undo: %v", err)
		}
		if size := int64(len(z.contents(w.path))); size != w.state.offset {
			t.Errorf("the file has %d bytes, want %d", size, w.state.offset)
		}
		w.Usage()
		requireStuck(t, w, s, syscall.EDQUOT)
		if waited := time.Since(start); waited != 0 {
			t.Errorf("append, usage and close waited %v for the undo", waited)
		}
		calls := z.truncates
		time.Sleep(2 * undoLimit)
		if z.truncates != calls {
			t.Error("the closed writer still truncates")
		}
		requireOpens(t, z, s, before)
	})
}

// TestFullUndoNothingToCut: no record of the frame found room, so the file
// never grew. The undo is done at once, without a truncate that would fail.
func TestFullUndoNothingToCut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := testStream(1)
		z := newZFSFull(t, s)
		w, before, err := fullWriter(t, z, s, 0, false)
		if strings.Contains(err.Error(), "undo of") || w.redo != nil || z.truncates != 0 {
			t.Errorf("%d truncates, repeated: %v, error %v", z.truncates, w.redo != nil, err)
		}
		z.powerLoss(t)
		requireOpens(t, z, s, before)
	})
}

// TestFullUndoPowerLoss cuts the power some time after the failed write.
func TestFullUndoPowerLoss(t *testing.T) {
	for name, c := range map[string]struct {
		onDisk bool
		raise  time.Duration // when the quota is raised (0: never)
		at     time.Duration
		torn   bool
	}{
		// 3: an fsync behind the failed truncate would log the half frame.
		"nothing synced": {at: time.Second / 2},
		// The repeated truncate is logged as soon as there is room.
		"room again": {onDisk: true, raise: 2 * time.Second, at: 4 * time.Second},
		// 4: the group holds the cut.
		"next group": {onDisk: true, at: 7 * time.Second},
		// What is left (undo's comment): the group before holds the frame.
		"known gap": {onDisk: true, at: 4 * time.Second, torn: true},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := testStream(1)
				z := newZFSFull(t, s)
				w, before, _ := fullWriter(t, z, s, 3, c.onDisk)
				if c.raise != 0 {
					time.Sleep(c.raise)
					z.setQuota(false, 0)
				}
				time.Sleep(c.at - c.raise)
				z.powerLoss(t)
				_ = w.Close() // the dead process: its file takes nothing more
				if !c.torn {
					requireOpens(t, z, s, before)
					return
				}
				var tail *TornTail
				if _, err := Recover(context.Background(), z, s, RecoveryOptions{}); !errors.As(err, &tail) {
					t.Fatalf("recover: %v; if the gap is closed, correct undo's comment", err)
				}
			})
		})
	}
}

// TestFullUndoEnds: the repetition ends with the first truncate that
// succeeds, after the group that frees the space; if none does, at the limit.
func TestFullUndoEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := testStream(1)
		z := newZFSFull(t, s)
		w, _, _ := fullWriter(t, z, s, 3, false)
		start := time.Now()
		<-w.redo.done
		if took := time.Since(start); took < zfsTXG || took > zfsTXG+undoEvery {
			t.Errorf("the undo took %v, want one transaction group", took)
		}
	})
	synctest.Test(t, func(t *testing.T) {
		s := testStream(1)
		b := &cutBackend{Backend: simulator(t, vfs.Config{}, s), keep: func(n int) int { return n / 2 }, err: syscall.EIO, truncateErr: syscall.EIO}
		w := mustWriter(t, b, s, testOptions(s))
		b.pick = kinds(0)
		if _, err := w.Append(context.Background(), testRecord(s)); err == nil || !strings.Contains(err.Error(), "undo of") {
			t.Fatalf("append: %v, want the failed undo too", err)
		}
		start := time.Now()
		<-w.redo.done
		if took := time.Since(start); took < 2*zfsTXG || took > 20*time.Second {
			t.Errorf("gave up after %v, want two transaction groups and a little more", took)
		}
	})
}

// TestUndoRepeatsAFailedCut: two truncates fail without cutting, the third
// works, and the volume opens.
func TestUndoRepeatsAFailedCut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := testStream(1)
		sim := simulator(t, vfs.Config{}, s)
		b := &cutBackend{Backend: sim, keep: func(n int) int { return n / 2 }, err: syscall.ENOSPC, truncateErr: syscall.ENOSPC, truncates: 2}
		w := mustWriter(t, b, s, testOptions(s))
		mustAppend(t, w, s)
		before := readAll(t, sim, s)
		b.pick = kinds(0)
		if _, err := w.Append(context.Background(), testRecord(s)); err == nil {
			t.Fatal("fixture: the write did not fail")
		}
		time.Sleep(3 * undoEvery)
		sim.Crash()
		requireGoesOn(t, sim, s, before)
	})
}

// TestStartAfterFullLogsTheSize: a stop at once, a raised quota and a start,
// all before the cut's group is written. The start's syncs log the writes of
// the half frame; without a truncate behind them a power loss replays them
// under the new frame, and the journal has garbage behind an acknowledged one.
func TestStartAfterFullLogsTheSize(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := testStream(1)
		z := newZFSFull(t, s)
		w, _, _ := fullWriter(t, z, s, 3, false)
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		z.setQuota(false, 0)
		if _, err := SyncAfter(context.Background(), z, s, defaultLimits(Limits{}), 0); err != nil {
			t.Fatal(err)
		}
		w = mustWriter(t, z, s, bigOptions(s, 50))
		mustAppend(t, w, s)
		want := readAll(t, z, s)
		z.powerLoss(t)
		_ = w.Close()
		requireOpens(t, z, s, want)
	})
}
