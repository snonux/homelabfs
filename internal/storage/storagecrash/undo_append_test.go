package storagecrash

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Task gc5: the journal writer undoes a frame write that failed or came up
// short. The cases kill the child inside that undo.

// undoPoints are the steps of the undo that leave a journal without half a
// frame: cut but not synced, and synced but the error not reported yet. A
// kill at segment.before-undo leaves half a frame
// (TestKilledBeforeUndoRefuses).
var undoPoints = []failpoint.Name{"segment.undo-truncated", "segment.undo-synced"}

// cutKinds are the frames a case cuts: a write's two, a handle's and a
// rotation's two.
var cutKinds = map[string]uint16{"mutation": 2, "commit": 3, "pin": 5, "open": 67, "seal": 68}

// undoCases cut the CutAt-th frame of a kind in half, with ENOSPC, and kill
// at the undo.
func undoCases() []crashCase {
	var cs []crashCase
	for _, h := range undoPoints {
		for _, m := range []struct{ reuse, trim bool }{{false, false}, {true, false}, {true, true}} {
			for _, kind := range []string{"mutation", "commit", "open", "seal"} {
				c := crashCase{Hook: h, Nth: 1, Arm: armLive, Seed: 1, Ops: 120, Reuse: m.reuse, Trim: m.trim, CutFrame: kind, CutAt: 60}
				if kind == "open" || kind == "seal" {
					c.CutAt = 1
				}
				if m.trim && c.CutAt == 1 {
					c.CutAt = 4 // after the first floor
				}
				cs = append(cs, c)
			}
		}
	}
	return cs
}

// cutSource cuts a journal write short with ENOSPC when pick says so; pick
// gets the frame's kind and length and returns how much is written. With kill
// set the write does not return: the child dies in it (inWrite).
type cutSource struct {
	storage.Filesystem
	pick func(kind uint16, n int) (keep int, cut bool)
	kill func()
}

func (s *cutSource) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	f, err := s.Filesystem.Open(ctx, name, flag, perm)
	if err != nil || !strings.HasSuffix(name, ".hfj") {
		return f, err
	}
	return &cutFile{File: f, pick: s.pick, kill: s.kill}, nil
}

type cutFile struct {
	vfs.File
	pick func(kind uint16, n int) (int, bool)
	kill func()
}

func (f *cutFile) WriteAt(ctx context.Context, p []byte, off int64) (int, error) {
	keep, cut := f.pick(binary.BigEndian.Uint16(p[14:]), len(p))
	if !cut {
		return f.File.WriteAt(ctx, p, off)
	}
	n, err := f.File.WriteAt(ctx, p[:keep], off)
	if err == nil && f.kill != nil {
		f.kill()
	}
	return n, errors.Join(err, syscall.ENOSPC)
}

// cutFrame makes the child's journal cut the case's frame.
func (ch *child) cutFrame() {
	var seen uint64
	var kill func()
	if ch.c.Hook == inWrite {
		kill = ch.kill
	}
	ch.n.c.Source = &cutSource{Filesystem: ch.n.c.Source, kill: kill, pick: func(kind uint16, n int) (int, bool) {
		if !ch.segmentOn.Load() || kind != cutKinds[ch.c.CutFrame] {
			return 0, false
		}
		seen++
		if ch.c.CutLess != 0 {
			return n - ch.c.CutLess, seen == ch.c.CutAt
		}
		return n / 2, seen == ch.c.CutAt
	}}
}

// TestKilledBeforeUndoRefuses: a kill between the short write and its undo
// leaves half a frame, as any kill inside a write may. Every start refuses
// with the torn tail and changes nothing in the journal, as before gc5.
func TestKilledBeforeUndoRefuses(t *testing.T) {
	for _, trim := range []bool{false, true} {
		c := crashCase{Hook: "segment.before-undo", Nth: 1, Arm: armLive, Seed: 1, Ops: 120, Reuse: trim, Trim: trim, CutFrame: "commit", CutAt: 60}
		t.Run(c.name(), func(t *testing.T) {
			t.Parallel()
			v := format(t, t.TempDir())
			v.Reuse, v.Trim = c.Reuse, c.Trim
			rep, err := crash(t, v, c)
			if err != nil || !rep.killed {
				t.Fatalf("killed %v, %v", rep.killed, err)
			}
			journal := filepath.Join(v.Base, "source")
			before := fileTree(t, journal)
			for range 2 {
				n := attach(t, v, nil)
				err = n.start(latestWorkspace(v.Base) + 1)
				n.close()
				var torn *segment.TornTail
				if !errors.As(err, &torn) {
					t.Fatalf("start over half a frame: %v", err)
				}
			}
			if err = sameTree(before, fileTree(t, journal)); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// fullSource is a journal on a full ZFS dataset, as far as the simulator can
// be one: a MUTATION is cut in half with EDQUOT and the disk already holds the
// half; a truncate then cuts and still returns EDQUOT until there is room, and
// a sync does not make that cut durable, so a power loss takes it back.
// internal/journal/segment/undo_full_test.go models the rest.
type fullSource struct {
	ownedSim
	mu          sync.Mutex
	armed, room bool
	cut         string        // the file with the half frame
	durable     chan struct{} // closed when the cut is
	once        sync.Once
}

type fullFile struct {
	vfs.File
	s      *fullSource
	name   string
	logged bool
}

func (s *fullSource) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	f, err := s.ownedSim.Open(ctx, name, flag, perm)
	if err != nil || !strings.HasSuffix(name, ".hfj") {
		return f, err
	}
	return &fullFile{File: f, s: s, name: name}, nil
}

func (s *fullSource) set(armed, room bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.armed, s.room = armed, room
}

func (f *fullFile) WriteAt(ctx context.Context, p []byte, off int64) (int, error) {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	if !f.s.armed || f.s.cut != "" || binary.BigEndian.Uint16(p[14:]) != cutKinds["mutation"] {
		return f.File.WriteAt(ctx, p, off)
	}
	f.s.cut = f.name
	_, err := f.File.WriteAt(ctx, p[:len(p)/2], off)
	return 0, errors.Join(syscall.EDQUOT, err, f.File.Sync(ctx))
}

func (f *fullFile) Truncate(ctx context.Context, size int64) error {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	if err := f.File.Truncate(ctx, size); err != nil || f.s.cut != f.name {
		return err
	}
	if !f.s.room {
		return syscall.EDQUOT
	}
	f.logged = true
	return nil
}

func (f *fullFile) Sync(ctx context.Context) error {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	if f.s.cut != f.name {
		return f.File.Sync(ctx)
	}
	if !f.logged {
		return nil
	}
	defer f.s.once.Do(func() { close(f.s.durable) })
	return f.File.Sync(ctx)
}

// undoLimit is segment's: how long an undo is repeated.
const undoLimit = 15 * time.Second

// undoLines keeps what the service logs about an undo.
type undoLines struct {
	mu    sync.Mutex
	lines []string
}

func (l *undoLines) logf(format string, args ...any) {
	if line := fmt.Sprintf(format, args...); strings.Contains(line, "undo of a failed write") {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.lines = append(l.lines, line)
	}
}

func (l *undoLines) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.lines)
}

func (l *undoLines) count(words string) (n int) {
	for _, line := range l.all() {
		if strings.Contains(line, words) {
			n++
		}
	}
	return n
}

// TestFullPoolPowerLoss: the power goes after a write that failed on a full
// dataset. Once a repeated truncate has succeeded the volume starts with every
// acknowledged command. Before that it is refused: the gap that the comment of
// segment's undo names. Neither a command nor the stop waits for the undo.
func TestFullPoolPowerLoss(t *testing.T) {
	for _, room := range []bool{true, false} {
		t.Run(fmt.Sprintf("room-%v", room), func(t *testing.T) {
			t.Parallel()
			v, _, after := killedTrimReports(t, midRun)
			sim, _ := simSource(t, v)
			src := &fullSource{ownedSim: ownedSim{sim}, durable: make(chan struct{})}
			var said undoLines
			n, err := startOnWith(t, v, src, nil, func(n *node) { n.c.Logf = said.logf })
			if err != nil {
				t.Fatal(err)
			}
			defer n.close()
			src.set(true, false)
			create := fsapi.Command{Operation: fsapi.Create, Parent: n.c.Storage.Root, Name: "full", Mode: 0o600, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}}
			start := time.Now()
			for range 2 { // the second is refused: the service is blocked
				if r, err := n.try(create); err != nil || r.Code == fsapi.OK {
					t.Fatalf("create on the full dataset: %v, %v", r.Code, err)
				}
			}
			// Whoever waits for the undo waits for its end: its own limit, or the
			// stop. A time alone says nothing, because a loaded machine is slow
			// without waiting.
			if ended := said.count("given up after"); !room && ended != 0 {
				t.Errorf("a command ended the undo or waited for it, %v after the start: %q", time.Since(start), said.all())
			}
			if room {
				src.set(true, true)
				select {
				case <-src.durable:
				case <-time.After(30 * time.Second):
					t.Fatal("the cut was never made durable")
				}
			}
			if err = n.stop(); err != nil {
				t.Fatal(err)
			}
			// The undo ended because the stop told it to: before its limit, and the
			// stop did not go on without it.
			if took := time.Since(start); !room && (took >= undoLimit || said.count("given up after") != 1 || said.count("the stop goes on without it") != 0) {
				t.Errorf("the commands and the stop took %v, the undo has a limit of %v: %q", took, undoLimit, said.all())
			}
			n.close()
			sim.Crash()
			m, err := startOn(t, v, sim, nil)
			if !room {
				var torn *segment.TornTail
				if !errors.As(err, &torn) {
					t.Fatalf("start: %v; if the gap is closed, correct undo's comment", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer m.close()
			got, err := m.snapshot()
			if err != nil {
				t.Fatal(err)
			}
			if d := diff(got, after); d != "" {
				t.Fatal(d)
			}
		})
	}
}

// fullReservations is the reservation directory on the same full dataset: a new
// file there finds no room either, and that blocks the service.
type fullReservations struct {
	storage.Filesystem
	s *fullSource
}

func (r fullReservations) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	if flag&os.O_CREATE != 0 && !r.s.room {
		return nil, syscall.EDQUOT
	}
	return r.Filesystem.Open(ctx, name, flag, perm)
}

// TestStartOnFullPool (review of gc5 on ZFS, B1): the service stops after the
// failed write and starts again while the dataset is still full. It serves
// reads and refuses every command that needs a frame, without blocking. Once
// there is room it takes writes again, and a power loss right after one keeps
// it.
func TestStartOnFullPool(t *testing.T) {
	v, _, after := killedTrimReports(t, midRun)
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

	full := func(n *node) { n.c.Reservations = fullReservations{n.c.Reservations, src} }
	if n, err = startOnWith(t, v, src, nil, full); err != nil {
		t.Fatalf("the start on the still full dataset: %v", err)
	}
	defer n.close()
	name := slices.Sorted(maps.Keys(after))[0]
	for _, c := range []fsapi.Command{create, {Operation: fsapi.Unlink, Parent: n.c.Storage.Root, Name: name}, create} {
		if r, err := n.try(c); err != nil || r.Code != fsapi.NoSpace {
			t.Fatalf("operation %d: %v, %v; want NoSpace", c.Operation, r.Code, err)
		}
		readUnpinned(t, n, name, after[name])
	}
	if got := n.service.Status().WritesRefused; got != segment.DatasetFull {
		t.Errorf("the status says %q", got)
	}
	src.set(true, true)
	if _, err = n.must(create); err != nil {
		t.Fatal(err)
	}
	if got := n.service.Status().WritesRefused; got != "" {
		t.Errorf("with room the status says %q", got)
	}
	sim.Crash()
	n.close()
	if n, err = startOn(t, v, sim, nil); err != nil {
		t.Fatal(err)
	}
	defer n.close()
	got, err := n.snapshot()
	if err != nil {
		t.Fatal(err)
	}
	after["full"] = got["full"]
	if _, ok := got["full"]; !ok || diff(got, after) != "" {
		t.Fatalf("the acknowledged create is there: %v; %s", ok, diff(got, after))
	}
}

// readUnpinned reads a root file as the NFS front end does, without a pin.
func readUnpinned(t *testing.T, n *node, name string, want []byte) {
	t.Helper()
	l, err := n.must(fsapi.Command{Operation: fsapi.Lookup, Parent: n.c.Storage.Root, Name: name, Unpinned: true})
	if err != nil {
		t.Fatal(err)
	}
	o, err := n.must(fsapi.Command{Operation: fsapi.Open, Object: l.Attr.Object, Flags: fsapi.OpenFlags{Access: fsapi.ReadOnly}})
	if err != nil {
		t.Fatal(err)
	}
	r, err := n.must(fsapi.Command{Operation: fsapi.Read, Handle: o.Handle, Size: int64(len(want)) + 1})
	if err != nil || !bytes.Equal(r.Data, want) {
		t.Fatalf("read %d bytes of %d: %v", len(r.Data), len(want), err)
	}
	for _, c := range []fsapi.Command{{Operation: fsapi.Release, Handle: o.Handle}, {Operation: fsapi.Forget, Object: l.Attr.Object, Count: 1}} {
		if _, err = n.must(c); err != nil {
			t.Fatal(err)
		}
	}
}
