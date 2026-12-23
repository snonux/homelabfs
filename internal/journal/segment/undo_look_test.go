package segment

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"

	"git.buetow.org/homelabfs/internal/vfs"
	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

// Tests for round 2 of the gc5 review: an undo that could not look at the file,
// and a start whose truncate fails for another reason than a full dataset.

// oddFS fails looks and truncates on request.
type oddFS struct {
	*zfsFull
	blind    atomic.Int32 // so many looks fail
	longer   atomic.Int64 // looks report so many bytes too many
	truncErr atomic.Pointer[error]
}

func (o *oddFS) Stat(ctx context.Context, name string) (vfs.Info, error) {
	if o.blind.Add(-1) >= 0 {
		return vfs.Info{}, syscall.EIO
	}
	info, err := o.zfsFull.Stat(ctx, name)
	info.Size += o.longer.Load()
	return info, err
}

func (o *oddFS) Open(ctx context.Context, name string, flags int, mode fs.FileMode) (vfs.File, error) {
	f, err := o.zfsFull.Open(ctx, name, flags, mode)
	if err != nil {
		return nil, err
	}
	return &oddFile{f, o}, nil
}

type oddFile struct {
	vfs.File
	o *oddFS
}

func (f *oddFile) Truncate(ctx context.Context, size int64) error {
	if err := f.o.truncErr.Load(); err != nil {
		return *err
	}
	return f.File.Truncate(ctx, size)
}

// TestBlindUndoCutsNothing: the looks right after the failed write fail, so the
// undo does not know how long the file was. A second writer's frame stays, and
// without one the cut still gets durable.
func TestBlindUndoCutsNothing(t *testing.T) {
	for _, second := range []bool{true, false} {
		synctest.Test(t, func(t *testing.T) {
			s := testStream(1)
			z := newZFSFull(t, s)
			o := &oddFS{zfsFull: z}
			w := mustWriter(t, o, s, z.options(s, 10))
			mustAppend(t, w, s)
			z.setQuota(true, 3)
			o.blind.Store(3) // before and after the cut, and redoLater's
			if _, err := w.Append(context.Background(), bigRecord(s, 4*zfsRecord)); !errors.Is(err, syscall.EDQUOT) {
				t.Fatalf("append: %v, want EDQUOT", err)
			}
			if w.redo == nil || o.blind.Load() != 0 {
				t.Fatalf("fixture: undo %v, %d looks left", w.redo, o.blind.Load())
			}
			z.setQuota(false, 0)
			line := "is durable after"
			if second {
				line = errUnseen.Error()
				w2 := mustWriter(t, z, s, z.options(s, 50))
				mustAppend(t, w2, s)
				defer func() { _ = w2.Close() }()
			}
			want := z.contents(w.path)
			<-w.redo.done
			if got := z.contents(w.path); !bytes.Equal(got, want) {
				t.Errorf("%d bytes left of %d", len(got), len(want))
			}
			if !hasLine(z, line) {
				t.Errorf("no line %q in %q", line, z.lines)
			}
			if err := w.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// TestFailedOpenReportsTheRunningUndo (R2-B1): NewWriter returns no writer that
// could be closed, so its error must say that the undo of its OPEN still runs.
func TestFailedOpenReportsTheRunningUndo(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := testStream(1)
		disk := &vfstest.Stuck{Disk: simulator(t, vfs.Config{}, s), Release: make(chan struct{})}
		disk.Full.Store(true)
		_, err := NewWriter(context.Background(), disk, s, testOptionsFrom(s, 10))
		var running UndoRunning
		if !errors.Is(err, syscall.EDQUOT) || !errors.Is(err, ErrUndoRunning) || !errors.As(err, &running) {
			t.Fatalf("%v; want EDQUOT and the running undo", err)
		}
		select {
		case <-running.Done:
			t.Fatal("done before the truncate has returned")
		default:
		}
		close(disk.Release)
		<-running.Done
	})
}

// TestRefusalNamesItsReason (R2-N2): the start's truncate fails, each time for
// another reason. Refusal tells them apart, and each change is logged once.
func TestRefusalNamesItsReason(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := testStream(1)
		z := newZFSFull(t, s)
		first := mustWriter(t, z, s, z.options(s, 10))
		mustAppend(t, first, s)
		if err := first.Close(); err != nil {
			t.Fatal(err)
		}
		o := &oddFS{zfsFull: z}
		fail := func(err error) { o.truncErr.Store(&err) }
		fail(syscall.EDQUOT)
		w := mustWriter(t, o, s, z.options(s, 50))
		for i, c := range []struct {
			set  func()
			want string
		}{
			{func() {}, "dataset-full"},
			{func() { fail(syscall.EIO) }, "truncate-failed"},
			{func() { o.longer.Store(1) }, "size-mismatch"},
			{func() { o.longer.Store(0); fail(syscall.ENOSPC) }, "dataset-full"},
		} {
			c.set()
			for range 3 {
				if err := w.Ready(context.Background()); !errors.Is(err, ErrNotReady) {
					t.Fatalf("%s: %v, want ErrNotReady", c.want, err)
				}
			}
			if got := w.Refusal(); got != c.want {
				t.Errorf("refusal %q, want %q", got, c.want)
			}
			if len(z.lines) != i+1 || !strings.Contains(z.lines[i], "("+c.want+")") {
				t.Errorf("after %s: %q", c.want, z.lines)
			}
		}
		o.truncErr.Store(nil)
		if err := w.Ready(context.Background()); err != nil || w.Refusal() != "" || len(z.lines) != 5 {
			t.Errorf("with room: %v, refusal %q, %q", err, w.Refusal(), z.lines)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
	})
}
