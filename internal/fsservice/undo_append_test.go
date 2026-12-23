package fsservice

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Task gc5: the journal writer undoes a frame write that failed or came up
// short, so a full pool no longer leaves a volume that never starts again.

// cutSource cuts one journal write of the picked frame kind short, with
// ENOSPC, as a pool that fills up inside the write does.
type cutSource struct {
	storage.Filesystem
	kind uint16 // the frame kind to cut; 0 cuts nothing
	keep func(n int) int
	// undo, when set, is what the truncate after the cut returns.
	undo error
	cut  bool
}

func (s *cutSource) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	f, err := s.Filesystem.Open(ctx, name, flag, perm)
	if err != nil || !strings.HasSuffix(name, ".hfj") {
		return f, err
	}
	return &cutFile{File: f, s: s}, nil
}

type cutFile struct {
	vfs.File
	s *cutSource
}

func (f *cutFile) WriteAt(ctx context.Context, p []byte, off int64) (int, error) {
	if f.s.kind == 0 || f.s.cut || binary.BigEndian.Uint16(p[14:]) != f.s.kind {
		return f.File.WriteAt(ctx, p, off)
	}
	f.s.cut = true
	n, err := f.File.WriteAt(ctx, p[:f.s.keep(len(p))], off)
	return n, errors.Join(err, syscall.ENOSPC)
}

func (f *cutFile) Truncate(ctx context.Context, size int64) error {
	if f.s.cut && f.s.undo != nil {
		return f.s.undo
	}
	return f.File.Truncate(ctx, size)
}

func half(n int) int { return n / 2 }

// frameKinds are the frames of a write and of a rotation.
var frameKinds = map[string]uint16{"mutation": 2, "commit": 3, "open": 67, "seal": 68}

// TestUndoneWriteReopens: ENOSPC inside each frame of a write or a rotation,
// at several places, then a normal stop. The next start serves every
// acknowledged write and not the failed one, in every mode; with a floor the
// blocked stop kept the S6b guard (task 0c5), and the next clean stop drops it.
func TestUndoneWriteReopens(t *testing.T) {
	keeps := map[string]func(int) int{"one": func(int) int { return 1 }, "half": half,
		"last": func(n int) int { return n - 1 }, "all": func(n int) int { return n }}
	for _, m := range stopModes {
		for frame, kind := range frameKinds {
			for cut, keep := range keeps {
				t.Run(fmt.Sprintf("%s/%s/%s", m.name, frame, cut), func(t *testing.T) {
					t.Parallel()
					x := newStopFixtureIn(t, 121, m)
					x.src.kind, x.src.keep = kind, keep
					x.block()
					x.stop(true)
					if x.check() {
						t.Error("the failed write is there: its frame was not undone")
					}
					x.after()
				})
			}
		}
	}
}

// TestFailedJournalStepReopens is TestBlockedCloseKeepsGuard's list of writer
// failpoints without a floor: Reuse off, and Reuse on with Trim off.
func TestFailedJournalStepReopens(t *testing.T) {
	for _, m := range stopModes[:2] {
		for _, point := range []string{
			"before-append", "after-append", "before-sync", "after-sync",
			"before-create", "after-create", "before-rename", "after-rename",
			"before-directory-sync", "after-directory-sync",
		} {
			for nth := 1; nth <= 2; nth++ {
				t.Run(fmt.Sprintf("%s/%s-%d", m.name, point, nth), func(t *testing.T) {
					t.Parallel()
					x := newStopFixtureIn(t, 121, m)
					x.fail = at(point, nth)
					x.block()
					x.stop(true)
					x.check()
					x.after()
				})
			}
		}
	}
}

// TestFailedUndoReopen: an undo that fails before it cut anything leaves half
// a frame, and every start refuses with the torn tail, not U1, as before gc5;
// the guard is kept. Once the file is cut, the volume starts.
func TestFailedUndoReopen(t *testing.T) {
	for _, m := range stopModes {
		for name, torn := range map[string]bool{"truncate": true, "before-undo": true, "undo-truncated": false, "undo-synced": false} {
			t.Run(m.name+"/"+name, func(t *testing.T) {
				t.Parallel()
				x := newStopFixtureIn(t, 121, m)
				x.src.kind, x.src.keep = frameKinds["commit"], half
				if name == "truncate" {
					x.src.undo = errInjected
				} else {
					x.fail = at(name, 1)
				}
				x.block()
				if !x.src.cut {
					t.Fatal("fixture: no write was cut")
				}
				x.stop(true)
				if !torn {
					x.check()
					x.after()
					return
				}
				for range 2 {
					var tail *segment.TornTail
					if err := x.restart(); !errors.As(err, &tail) {
						t.Fatalf("start over half a frame: %v", err)
					}
				}
			})
		}
	}
}

// TestKernelShortWriteReopens: a real short write. A child runs with a file
// size limit, which stops the kernel in the middle of a frame; after the
// blocked stop the limit is raised ("space is free") and the volume starts.
func TestKernelShortWriteReopens(t *testing.T) {
	for _, m := range stopModes {
		t.Run(m.name, func(t *testing.T) {
			t.Parallel()
			cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestKernelShortWriteChild$", "-test.v")
			cmd.Env = append(os.Environ(), "HFS_TEST_SHORT_WRITE="+m.name)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if !strings.Contains(string(out), "the kernel wrote ") {
				t.Fatalf("the child did not run its test:\n%s", out)
			}
		})
	}
}

func TestKernelShortWriteChild(t *testing.T) {
	mode := os.Getenv("HFS_TEST_SHORT_WRITE")
	if mode == "" {
		t.Skip("child only")
	}
	for _, m := range stopModes {
		if m.name == mode {
			kernelShortWrite(t, m)
		}
	}
}

func kernelShortWrite(t *testing.T, m stopMode) {
	var limit syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &limit); err != nil {
		t.Fatal(err)
	}
	free := limit
	x := &stopFixture{fixture: setup(t, "os")}
	var raw error
	x.c.Source = limitedSource{x.c.Source, &raw}
	x.c.Storage.Reuse, x.c.Storage.Trim = m.reuse, m.trim
	x.c.Segment.MaximumBytes = 1 << 20
	x.start()
	x.h = x.create(x.c.Storage.Root, "a").Handle
	// Large enough for the index file, and inside a frame of the journal.
	limit.Cur = 262144
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &limit); err != nil {
		t.Fatal(err)
	}
	for n := 0; ; n++ {
		if n == 80 {
			t.Fatal("the limit was never reached")
		}
		block := make([]byte, 4096)
		block[0] = byte(n + 1)
		r := x.request(fsapi.Command{Operation: fsapi.Write, Handle: x.h, Data: block})
		if r.Code != fsapi.OK {
			break
		}
		x.want = block
	}
	// The count in raw is 0 although the kernel wrote up to the limit:
	// os.File.WriteAt drops the bytes of the call that then failed.
	var off, size uint64
	if raw != nil {
		_, _ = fmt.Sscanf(raw.Error(), "source write offset=%d bytes=%d", &off, &size)
	}
	if !errors.Is(raw, syscall.EFBIG) || off >= 262144 || off+size <= 262144 || x.service.State() != Blocked {
		t.Fatalf("fixture: want a write across the limit: %v (%v)", raw, x.service.State())
	}
	t.Logf("the kernel wrote part of a frame: %v", raw)
	if err := x.service.Close(); err != nil {
		t.Fatal(err)
	}
	x.service = nil
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &free); err != nil {
		t.Fatal(err)
	}
	x.check() // the last acknowledged block, not the failed one
	if code := x.write(); code != fsapi.OK {
		t.Fatalf("write after the restart: %v", code)
	}
}
