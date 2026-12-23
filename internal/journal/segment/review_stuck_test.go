package segment

import (
	"context"
	"errors"
	"io/fs"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"git.buetow.org/homelabfs/internal/vfs"
)

// stuckFS lets one truncate hang until release is closed, as on a suspended
// pool, and then carries it out. Nothing else waits: unlike the kernel, it
// does not make the file's other calls queue behind the hanging one.
type stuckFS struct {
	*zfsFull
	armed   atomic.Bool
	release chan struct{}
}

type stuckFile struct {
	vfs.File
	b *stuckFS
}

func (b *stuckFS) Open(ctx context.Context, name string, flags int, mode fs.FileMode) (vfs.File, error) {
	f, err := b.zfsFull.Open(ctx, name, flags, mode)
	if err != nil {
		return nil, err
	}
	return &stuckFile{f, b}, nil
}

func (f *stuckFile) Truncate(ctx context.Context, size int64) error {
	if f.b.armed.CompareAndSwap(true, false) {
		<-f.b.release
	}
	return f.File.Truncate(ctx, size)
}

// TestReviewNoGuardAfterGivingUp (review of gc5 on ZFS, round 2, question 3)
// pins a known limit. The repetition's truncate hangs after its look at the
// file; Close gives up (ErrUndoRunning); a new writer in the same process
// appends a frame; then the truncate returns and is carried out. Nothing in
// this package stops it: on a file system that does not order calls to one
// file, it cuts the acknowledged frame. On FreeBSD/ZFS the hanging truncate
// holds the vnode and range locks, so the new writer's reads and writes wait
// behind it (argued, not measured). The guard is the volume's lock, one level
// up: its owner keeps it until the truncate has returned (CloseLock), so the
// product makes no such second writer. If NewWriter gets a guard of its own,
// this test must change.
func TestReviewNoGuardAfterGivingUp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := testStream(1)
		z := newZFSFull(t, s)
		b := &stuckFS{zfsFull: z, release: make(chan struct{})}
		w1 := mustWriter(t, b, s, bigOptions(s, 10))
		mustAppend(t, w1, s)
		before := readAll(t, z, s)
		z.setQuota(true, 3)
		if _, err := w1.Append(context.Background(), bigRecord(s, 512<<10)); err == nil || w1.redo == nil {
			t.Fatalf("fixture: %v, repeated %v", err, w1.redo != nil)
		}
		b.armed.Store(true)
		z.setQuota(false, 0)
		time.Sleep(undoEvery + time.Millisecond) // the repetition hangs in its truncate
		if err := w1.Close(); !errors.Is(err, ErrUndoRunning) {
			t.Fatalf("close: %v, want ErrUndoRunning", err)
		}
		w2 := mustWriter(t, z, s, bigOptions(s, 50))
		mustAppend(t, w2, s)
		if err := w2.Close(); err != nil {
			t.Fatal(err)
		}
		close(b.release)
		<-w1.redo.done
		if got, acked := records(readAll(t, z, s)), records(before)+1; got != acked-1 {
			t.Fatalf("%d records, %d acknowledged: the limit has changed, update this test", got, acked)
		}
	})
}
