package normalnode

import (
	"context"
	"crypto/sha256"
	"fmt"
	"hash"
	"io/fs"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
)

// reviewCalls writes down every call on a journal root: name, arguments and bytes.
type reviewCalls struct {
	*syncDisk
	// sizes: the frames of the role world carry the time of day, so only their lengths count.
	sizes bool
	mu    sync.Mutex
	h     hash.Hash
	n     int
}

func (c *reviewCalls) note(format string, args ...any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.n++
	_, _ = fmt.Fprintf(c.h, format+"\n", args...)
}

func (c *reviewCalls) bytes(b []byte) []byte {
	if c.sizes {
		return nil
	}
	return b
}

func (c *reviewCalls) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	f, err := c.syncDisk.Open(ctx, name, flag, mode)
	c.note("open %s %x %o %v", name, flag, mode, err)
	if err != nil {
		return nil, err
	}
	return reviewCallFile{f, c, name}, nil
}

func (c *reviewCalls) SyncDir(ctx context.Context, name string) error {
	c.note("syncdir %s", name)
	return c.syncDisk.SyncDir(ctx, name)
}

func (c *reviewCalls) Mkdir(ctx context.Context, name string, mode fs.FileMode) error {
	c.note("mkdir %s %o", name, mode)
	return c.syncDisk.Mkdir(ctx, name, mode)
}

func (c *reviewCalls) OpenDir(ctx context.Context, name string) (vfs.Dir, error) {
	c.note("opendir %s", name)
	return c.syncDisk.OpenDir(ctx, name)
}

func (c *reviewCalls) Stat(ctx context.Context, name string) (vfs.Info, error) {
	c.note("stat %s", name)
	return c.syncDisk.Stat(ctx, name)
}

func (c *reviewCalls) Rename(ctx context.Context, from, to string) error {
	c.note("rename %s %s", from, to)
	return c.syncDisk.Rename(ctx, from, to)
}

func (c *reviewCalls) Unlink(ctx context.Context, name string) error {
	c.note("unlink %s", name)
	return c.syncDisk.Unlink(ctx, name)
}

type reviewCallFile struct {
	vfs.File
	c    *reviewCalls
	name string
}

func (f reviewCallFile) Stat(ctx context.Context) (vfs.Info, error) {
	f.c.note("fstat %s", f.name)
	return f.File.(vfs.Statter).Stat(ctx)
}

func (f reviewCallFile) ReadAt(ctx context.Context, b []byte, at int64) (int, error) {
	n, err := f.File.ReadAt(ctx, b, at)
	f.c.note("read %s %d %d %d %v %x", f.name, at, len(b), n, err, f.c.bytes(b[:n]))
	return n, err
}

func (f reviewCallFile) WriteAt(ctx context.Context, b []byte, at int64) (int, error) {
	f.c.note("write %s %d %d %x", f.name, at, len(b), f.c.bytes(b))
	return f.File.WriteAt(ctx, b, at)
}

func (f reviewCallFile) Sync(ctx context.Context) error {
	f.c.note("sync %s", f.name)
	return f.File.Sync(ctx)
}

func (f reviewCallFile) Close() error {
	f.c.note("close %s", f.name)
	return f.File.Close()
}

// reviewOffDigest is the same on 137d4859, before step 5, and on b0813386.
const reviewOffDigest = "ae6cde410a5b3a35b3c6e328232a470c"

// Key off: the shared journals that step 5 touched make the same calls on the disk, in the same
// order and with the same bytes, over journals that are whole, empty and torn, and in every role of a write.
func TestReviewT65OffCalls(t *testing.T) {
	sum := sha256.New()
	calls := 0
	disk := &reviewCalls{syncDisk: newSyncDisk(t), h: sum}
	writeJournal(t, disk, earlierJournal(id(60)), 7)
	writeJournal(t, disk, earlierJournal(id(61)), 0)
	writeJournal(t, disk, earlierJournal(id(62)), 4)
	tear(t, disk, earlierJournal(id(62)), 5)
	js := NewSharedJournals(disk, sharedLimits)
	for range 2 {
		all, err := js.Earlier(t.Context(), testAuthorityValue(), id(2), id(50))
		torn, terr := js.Torn(t.Context(), testAuthorityValue(), id(2), id(50))
		disk.note("%v %v %d %v %v", streamsOf(all), err, len(torn), terr, js.isOpen(earlierJournal(id(60))))
	}
	calls += disk.n
	var disks [roles]*reviewCalls
	w, b := newRoleWorldWith(t, 7, func(role int, c *RoleConfig) {
		disks[role] = &reviewCalls{syncDisk: newSyncDisk(t), h: sha256.New(), sizes: true}
		c.Journals = NewSharedJournals(disks[role], sharedLimits)
	})
	w.install()
	b.connectAll()
	q, p := b.claim(roleC, "file")
	b.request(q, p)
	if err := b.drain(); err != nil {
		t.Fatal(err)
	}
	for _, d := range disks {
		_, _ = fmt.Fprintf(sum, "%x\n", d.h.Sum(nil))
		calls += d.n
	}
	if got := fmt.Sprintf("%x", sum.Sum(nil)[:16]); got != reviewOffDigest || calls < 100 {
		t.Fatalf("%d calls, digest %s, want %s", calls, got, reviewOffDigest)
	}
}
