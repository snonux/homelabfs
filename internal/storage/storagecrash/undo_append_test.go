package storagecrash

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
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

// cutKinds are the frames a case cuts: a write's two and a rotation's two.
var cutKinds = map[string]uint16{"mutation": 2, "commit": 3, "open": 67, "seal": 68}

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
// gets the frame's kind and length and returns how much is written.
type cutSource struct {
	storage.Filesystem
	pick func(kind uint16, n int) (keep int, cut bool)
}

func (s *cutSource) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	f, err := s.Filesystem.Open(ctx, name, flag, perm)
	if err != nil || !strings.HasSuffix(name, ".hfj") {
		return f, err
	}
	return &cutFile{File: f, pick: s.pick}, nil
}

type cutFile struct {
	vfs.File
	pick func(kind uint16, n int) (int, bool)
}

func (f *cutFile) WriteAt(ctx context.Context, p []byte, off int64) (int, error) {
	keep, cut := f.pick(binary.BigEndian.Uint16(p[14:]), len(p))
	if !cut {
		return f.File.WriteAt(ctx, p, off)
	}
	n, err := f.File.WriteAt(ctx, p[:keep], off)
	return n, errors.Join(err, syscall.ENOSPC)
}

// cutFrame makes the child's journal cut the case's frame.
func (ch *child) cutFrame() {
	var seen uint64
	ch.n.c.Source = &cutSource{Filesystem: ch.n.c.Source, pick: func(kind uint16, n int) (int, bool) {
		if !ch.segmentOn.Load() || kind != cutKinds[ch.c.CutFrame] {
			return 0, false
		}
		seen++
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
	mu               sync.Mutex
	armed, cut, room bool
	durable          chan struct{} // closed when the cut is
}

type fullFile struct {
	vfs.File
	s      *fullSource
	logged bool
}

func (s *fullSource) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	f, err := s.ownedSim.Open(ctx, name, flag, perm)
	if err != nil || !strings.HasSuffix(name, ".hfj") {
		return f, err
	}
	return &fullFile{File: f, s: s}, nil
}

func (s *fullSource) set(armed, room bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.armed, s.room = armed, room
}

func (f *fullFile) WriteAt(ctx context.Context, p []byte, off int64) (int, error) {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	if !f.s.armed || f.s.cut || binary.BigEndian.Uint16(p[14:]) != cutKinds["mutation"] {
		return f.File.WriteAt(ctx, p, off)
	}
	f.s.cut = true
	_, err := f.File.WriteAt(ctx, p[:len(p)/2], off)
	return 0, errors.Join(syscall.EDQUOT, err, f.File.Sync(ctx))
}

func (f *fullFile) Truncate(ctx context.Context, size int64) error {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	if err := f.File.Truncate(ctx, size); err != nil || !f.s.cut {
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
	if !f.s.cut {
		return f.File.Sync(ctx)
	}
	if !f.logged {
		return nil
	}
	defer close(f.s.durable)
	return f.File.Sync(ctx)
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
			n, err := startOn(t, v, src, nil)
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
			if took := time.Since(start); !room && took > 5*time.Second {
				t.Errorf("the commands and the stop took %v", took)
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
