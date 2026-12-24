package storagecrash

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// A SIGKILL can cut a journal write short: the kernel looks for the signal
// between two pages of a pwrite. The start then refuses the torn tail, by
// design, until the operator's repair cuts it. So the harness runs that repair,
// and only where it is right: the child reports each journal write, and the
// tail must be the one write that had not returned at the kill.

// inWrite kills the child inside the write of the case's CutFrame.
const inWrite failpoint.Name = "segment.in-write"

// journalWrite is a journal write that a child began.
type journalWrite struct {
	name        string
	off, length int64
}

// watchedSource reports the child's journal writes: "W name offset length"
// before each and "w" once it returned.
type watchedSource struct {
	storage.Filesystem
	report func(string)
}

func (s watchedSource) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	f, err := s.Filesystem.Open(ctx, name, flag, perm)
	if err != nil || !strings.HasSuffix(name, ".hfj") {
		return f, err
	}
	return watchedFile{f, name, s.report}, nil
}

type watchedFile struct {
	vfs.File
	name   string
	report func(string)
}

func (f watchedFile) WriteAt(ctx context.Context, p []byte, off int64) (int, error) {
	f.report(fmt.Sprintf("W %s %d %d", f.name, off, len(p)))
	n, err := f.File.WriteAt(ctx, p, off)
	f.report("w")
	return n, err
}

// tornInWrite requires that tail is what the kill left of the journal write in
// flight: it begins where that write began and lacks a part of it. Any other
// torn tail is in a frame whose write had returned, which the child may have
// synced and acknowledged.
func (rep reports) tornInWrite(tail segment.Tail) error {
	w := rep.writing
	if w == nil {
		return fmt.Errorf("torn tail at %d of %d, but no journal write was in flight", tail.Boundary, tail.Size)
	}
	if tail.Name != w.name || tail.Boundary != w.off || tail.Size >= w.off+w.length {
		return fmt.Errorf("torn tail %s at %d of %d, but the journal write in flight was %s at %d, %d bytes",
			tail.Name, tail.Boundary, tail.Size, w.name, w.off, w.length)
	}
	return nil
}

// reopenKilled is the first reopen after a kill. A torn tail of the journal
// write in flight goes through the operator's repair, and the volume must then
// open; the caller compares it with the model as after any kill. Every other
// refusal is returned.
func reopenKilled(t *testing.T, v volume, c crashCase, rep reports, mutant bool) (*node, error) {
	t.Helper()
	n, err := reopen(t, v, mutant, c.Progress)
	var torn *segment.TornTail
	if !errors.As(err, &torn) {
		return n, err
	}
	if bad := rep.tornInWrite(torn.Tail); bad != nil {
		return nil, fmt.Errorf("%w: %w", bad, err)
	}
	plan, err := repairer{v: v}.plan(t)
	if err == nil && (plan.Segment != torn.Name || plan.Boundary != torn.Boundary || plan.Size != torn.Size) {
		err = fmt.Errorf("the repair plans %+v for the tail %+v", plan, torn.Tail)
	}
	if err == nil {
		err = (repairer{v: v}).repair(t, plan.Digest)
	}
	if err == nil && c.AfterRepair != nil {
		err = c.AfterRepair(v)
	}
	if err != nil {
		return nil, fmt.Errorf("repair of the torn tail at %d of %d: %w", torn.Boundary, torn.Size, err)
	}
	t.Logf("torn tail at %d of %d (journal write in flight, %d bytes): repaired", torn.Boundary, torn.Size, rep.writing.length)
	if n, err = reopen(t, v, mutant, c.Progress); err != nil {
		return nil, fmt.Errorf("after the repair of the torn tail: %w", err)
	}
	return n, nil
}

// inWriteCases kill inside a journal write of each kind of frame that leaves a
// torn tail (a start removes a segment with a torn OPEN, task b65).
func inWriteCases() []crashCase {
	var cs []crashCase
	for _, m := range []struct{ reuse, trim bool }{{false, false}, {true, false}, {true, true}} {
		for _, kind := range []string{"mutation", "commit", "pin", "seal"} {
			c := crashCase{Hook: inWrite, Nth: 1, Arm: armLive, Seed: 1, Ops: 120, Reuse: m.reuse, Trim: m.trim, CutFrame: kind, CutAt: 60}
			if kind == "seal" {
				c.CutAt = 1
				if m.trim {
					c.CutAt = 4 // after the first floor
				}
			}
			cs = append(cs, c)
		}
	}
	return cs
}

// TestKilledInJournalWrite: a kill inside a journal write leaves a torn tail;
// after the repair the volume serves what was acknowledged, over two starts.
func TestKilledInJournalWrite(t *testing.T) {
	for _, c := range inWriteCases() {
		t.Run(c.name(), func(t *testing.T) {
			t.Parallel()
			repairs := 0
			c.AfterRepair = func(volume) error { repairs++; return nil }
			if err := verdict(c, runCase(t, c, false), true); err != nil {
				t.Fatal(err)
			}
			if repairs != 1 {
				t.Fatalf("%d repairs, want 1", repairs)
			}
		})
	}
}

// frameSpot is a frame of the journal's last segment.
type frameSpot struct {
	off, size int64
	kind      uint16
}

// lastSegment is the path of the journal's last segment and its whole frames.
func lastSegment(t *testing.T, v volume) (string, []frameSpot) {
	t.Helper()
	files := segmentFiles(t, v)
	path := probeFile(v, frameAt{file: files[len(files)-1].name})
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var frames []frameSpot
	for off := int64(0); off+24 <= int64(len(raw)); {
		f := frameSpot{off, int64(binary.BigEndian.Uint32(raw[off+20:])), binary.BigEndian.Uint16(raw[off+14:])}
		if off+f.size > int64(len(raw)) {
			break
		}
		frames = append(frames, f)
		off += f.size
	}
	if len(frames) < 3 {
		t.Fatalf("%d frames in %s", len(frames), path)
	}
	return path, frames
}

// TestTornTailMutants: a torn tail excuses nothing else. Each mutant damages a
// killed volume in a way that costs, or may cost, an acknowledged command, and
// must fail for that reason.
func TestTornTailMutants(t *testing.T) {
	killed := inWriteCases()[0] // a MUTATION, Reuse off
	tear := func(back int) func(*testing.T, volume) error {
		return func(t *testing.T, v volume) error {
			path, frames := lastSegment(t, v)
			f := frames[len(frames)-back]
			return os.Truncate(path, f.off+f.size/2)
		}
	}
	for _, m := range []struct {
		name          string
		c             crashCase
		kill, repair  func(*testing.T, volume) error // the damage after the kill, after the repair
		want, notWant string
	}{
		{name: "no write in flight", want: "no journal write was in flight",
			c:    crashCase{Hook: failpoint.ApplyBeforeApply, Nth: 60, Arm: armLive, Seed: 1, Ops: 120},
			kill: tear(1)},
		{name: "torn before an acknowledged frame", want: "but the journal write in flight was", c: killed, kill: tear(2)},
		{name: "damaged acknowledged frame", want: "CRC32C", notWant: "torn tail", c: killed,
			kill: func(t *testing.T, v volume) error {
				path, frames := lastSegment(t, v)
				f, err := os.OpenFile(path, os.O_RDWR, 0)
				if err != nil {
					return err
				}
				_, err = f.WriteAt([]byte{0xff, 0xfe, 0xfd}, frames[1].off+frames[1].size/2)
				return errors.Join(err, f.Close())
			}},
		{name: "the repair loses an acknowledged command", want: "neither absent nor applied", c: killed,
			repair: func(t *testing.T, v volume) error {
				path, frames := lastSegment(t, v)
				for i := len(frames) - 1; i > 0; i-- {
					if frames[i].kind == cutKinds["mutation"] {
						return os.Truncate(path, frames[i].off)
					}
				}
				return errors.New("no MUTATION to lose")
			}},
	} {
		t.Run(m.name, func(t *testing.T) {
			t.Parallel()
			damaged := false
			damage := func(f func(*testing.T, volume) error) func(volume) error {
				return func(v volume) error { damaged = true; return f(t, v) }
			}
			if m.kill != nil {
				m.c.Expect = damage(m.kill)
			}
			if m.repair != nil {
				m.c.AfterRepair = damage(m.repair)
			}
			err := verdict(m.c, runCase(t, m.c, false), true)
			if !damaged || err == nil || !strings.Contains(err.Error(), m.want) || m.notWant != "" && strings.Contains(err.Error(), m.notWant) {
				t.Fatalf("damaged %v, verdict %v; want a failure with %q and not %q", damaged, err, m.want, m.notWant)
			}
			t.Log(err)
		})
	}
}
