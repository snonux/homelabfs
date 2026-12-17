package fsservice

import (
	"context"
	"io/fs"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// readCounter wraps the journal source and counts the bytes read from it
// (task f55). It counts work, not time, so the test is stable on any host.
type readCounter struct {
	storage.Filesystem
	bytes atomic.Int64
}

func (c *readCounter) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	f, err := c.Filesystem.Open(ctx, name, flag, perm)
	if err != nil {
		return nil, err
	}
	return &countedFile{File: f, n: &c.bytes}, nil
}

type countedFile struct {
	vfs.File
	n *atomic.Int64
}

func (f *countedFile) ReadAt(ctx context.Context, p []byte, off int64) (int, error) {
	n, err := f.File.ReadAt(ctx, p, off)
	f.n.Add(int64(n))
	return n, err
}

// writeCommit is one 4 KiB-class overwrite plus its file commit, as task 455
// measured it: Write, then a FileDurability Sync on the same handle.
func (f *fixture) writeCommit(h fsapi.OpenHandle, i int) {
	f.t.Helper()
	data := []byte{byte(i), byte(i >> 8), 1, 2, 3, 4, 5, 6}
	f.ok(fsapi.Command{Operation: fsapi.Write, Handle: h, Offset: 0, Data: data})
	f.ok(fsapi.Command{Operation: fsapi.Sync, Handle: h, Durability: fsapi.FileDurability})
}

// TestCommitRereadBoundedByHistory (task f55; Performance.md "Write cost must
// not grow with stored data"): the journal bytes read back from the source
// for one write plus commit must not grow with the number of earlier
// commits. It takes the largest reread among the ten commits ending after
// 10, 160 and 1000 commits, and requires that no commit fell back to the
// complete verification. Before f55 this read about 26 KB, 347 KB and
// 2.1 MB (twice the journal) and took about three minutes.
func TestCommitRereadBoundedByHistory(t *testing.T) {
	f := setup(t, "sim")
	counter := &readCounter{Filesystem: f.c.Source}
	f.c.Source = counter
	f.start()
	h := f.create(f.c.Storage.Root, "history").Handle
	complete := f.service.tail.complete.Load()
	samples := map[int]int64{}
	took := map[int]time.Duration{}
	for i := 1; i <= 1000; i++ {
		before, start := counter.bytes.Load(), time.Now()
		f.writeCommit(h, i)
		for _, n := range []int{10, 160, 1000} {
			if i > n-10 && i <= n {
				samples[n] = max(samples[n], counter.bytes.Load()-before)
				took[n] += time.Since(start)
			}
		}
	}
	t.Logf("largest source bytes reread per write+commit: at 10: %d, at 160: %d, at 1000: %d", samples[10], samples[160], samples[1000])
	t.Logf("mean time per write+commit over 10 commits (informational): at 10: %v, at 160: %v, at 1000: %v", took[10]/10, took[160]/10, took[1000]/10)
	if got := f.service.tail.complete.Load(); got != complete {
		t.Errorf("%d complete verifications on the commit path, want none", got-complete)
	}
	// One commit appends well under 4 KiB of journal (a rotation adds one
	// segment's OPEN); allow reading back a small fixed multiple of that.
	const bound = 16 << 10
	for _, n := range []int{10, 160, 1000} {
		if samples[n] > bound {
			t.Errorf("commit after %d earlier commits reread %d source bytes, want <= %d (bounded, not growing with history)", n, samples[n], bound)
		}
	}
	if samples[1000] > 2*samples[10]+4096 {
		t.Errorf("reread grows with history: %d bytes at 10 commits, %d at 1000", samples[10], samples[1000])
	}
	f.data(h, []byte{byte(1000 & 0xff), byte(1000 >> 8), 1, 2, 3, 4, 5, 6})
}
