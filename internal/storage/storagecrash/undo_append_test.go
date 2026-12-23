package storagecrash

import (
	"context"
	"encoding/binary"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/failpoint"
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
