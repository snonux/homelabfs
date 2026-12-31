package fsservice

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// faultSource fails the next read, write or sync of a journal segment once
// it is armed, and counts bytes read (task f55 trigger tests).
type faultSource struct {
	storage.Filesystem
	read, write, sync atomic.Bool
	bytes             atomic.Int64
}

var errInjected = errors.New("injected journal fault")

func (s *faultSource) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	f, err := s.Filesystem.Open(ctx, name, flag, perm)
	if err != nil || !strings.HasSuffix(name, ".hfj") {
		return f, err
	}
	return &faultFile{File: f, s: s}, nil
}

type faultFile struct {
	vfs.File
	s *faultSource
}

func (f *faultFile) ReadAt(ctx context.Context, p []byte, off int64) (int, error) {
	if f.s.read.CompareAndSwap(true, false) {
		return 0, errInjected
	}
	n, err := f.File.ReadAt(ctx, p, off)
	f.s.bytes.Add(int64(n))
	return n, err
}

func (f *faultFile) WriteAt(ctx context.Context, p []byte, off int64) (int, error) {
	if f.s.write.CompareAndSwap(true, false) {
		return 0, errInjected
	}
	return f.File.WriteAt(ctx, p, off)
}

func (f *faultFile) Sync(ctx context.Context) error {
	if f.s.sync.CompareAndSwap(true, false) {
		return errInjected
	}
	return f.File.Sync(ctx)
}

func (f *faultFile) DataSync(ctx context.Context) error {
	if f.s.sync.CompareAndSwap(true, false) {
		return errInjected
	}
	return f.File.DataSync(ctx)
}

// tailFixture is a sim service with a faultSource and one open file "f".
type tailFixture struct {
	*fixture
	src    *faultSource
	sim    *vfs.Simulator
	handle fsapi.OpenHandle
	object fsapi.ObjectID
}

func newTailFixture(t *testing.T, check PrefixCheck) *tailFixture {
	return newTailFixtureOn(t, check, func(s storage.Filesystem) storage.Filesystem { return s })
}

// newTailFixtureOn is newTailFixture on the source that wrap returns. A test may not exchange the source
// later: the check of the prefix reads it from the start of the service on.
func newTailFixtureOn(t *testing.T, check PrefixCheck, wrap func(storage.Filesystem) storage.Filesystem) *tailFixture {
	f := setup(t, "sim")
	x := &tailFixture{fixture: f, sim: f.c.Source.(*vfs.Simulator)}
	x.src = &faultSource{Filesystem: wrap(f.c.Source)}
	f.c.Source = x.src
	f.c.PrefixCheck = check
	f.start()
	r := f.create(f.c.Storage.Root, "f")
	x.handle, x.object = r.Handle, r.Attr.Object
	return x
}

func content(i int) []byte { return []byte{byte(i), byte(i >> 8), 1, 2, 3, 4, 5, 6} }

func (x *tailFixture) commits(from, to int) {
	for i := from; i <= to; i++ {
		x.writeCommit(x.handle, i)
	}
}

func (x *tailFixture) complete() uint64 { return x.service.tail.complete.Load() }

func (x *tailFixture) tailValid() bool {
	t := &x.service.tail
	t.mu.Lock()
	defer t.mu.Unlock()
	return x.service.tailBound()
}

// writeExpect writes and syncs content(i) and requires code.
func (x *tailFixture) writeExpect(i int, code fsapi.Errno) {
	x.t.Helper()
	r := x.request(fsapi.Command{Operation: fsapi.Write, Handle: x.handle, Offset: 0, Data: content(i)})
	if r.Code != code {
		x.t.Fatalf("write %d: %v, want %v", i, r.Code, code)
	}
}

// restart closes the service, optionally crashes every root, and serves the
// same source from a fresh workspace; it returns New's error.
func (x *tailFixture) restart(crash bool) error {
	x.t.Helper()
	if x.service != nil {
		if err := x.service.Close(); err != nil && !errors.Is(err, segment.ErrClosed) {
			x.t.Fatal(err)
		}
		x.service = nil
	}
	if crash {
		for _, root := range x.roots {
			root.(*vfs.Simulator).Crash()
		}
	}
	x.workspace()
	s, err := New(x.t.Context(), x.c)
	if err != nil {
		return err
	}
	x.service = s
	return nil
}

// reopen opens "f" in a restarted service and checks its content.
func (x *tailFixture) reopen(want []byte) {
	x.t.Helper()
	l := x.ok(fsapi.Command{Operation: fsapi.Lookup, Parent: x.c.Storage.Root, Name: "f"})
	if l.Attr.Object != x.object {
		x.t.Fatal("restart changed identity")
	}
	h := x.ok(fsapi.Command{Operation: fsapi.Open, Object: l.Attr.Object, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite}})
	x.handle = h.Handle
	x.data(x.handle, want)
}

// segments lists the stream's segment files, in stream order.
func (x *tailFixture) segments() []string {
	x.t.Helper()
	d, err := x.sim.OpenDir(x.t.Context(), x.c.Stream.Directory())
	if err != nil {
		x.t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	var names []string
	for {
		entries, err := d.ReadDir(x.t.Context(), 64)
		for _, e := range entries {
			names = append(names, e.Name)
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			x.t.Fatal(err)
		}
	}
	slices.Sort(names)
	return names
}

// closedSegments returns at least n sealed segment paths, oldest first.
func (x *tailFixture) closedSegments(n int) []string {
	x.t.Helper()
	var closed []string
	for _, name := range x.segments() {
		if !strings.HasSuffix(name, "-open.hfj") {
			closed = append(closed, path.Join(x.c.Stream.Directory(), name))
		}
	}
	if len(closed) < n {
		x.t.Fatalf("%d sealed segments, want %d", len(closed), n)
	}
	return closed
}

func (x *tailFixture) readFile(name string) []byte {
	x.t.Helper()
	f, err := x.sim.Open(x.t.Context(), name, os.O_RDONLY, 0)
	if err != nil {
		x.t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	info, err := x.sim.Stat(x.t.Context(), name)
	if err != nil {
		x.t.Fatal(err)
	}
	raw := make([]byte, info.Size)
	if _, err := f.ReadAt(x.t.Context(), raw, 0); err != nil && !errors.Is(err, io.EOF) {
		x.t.Fatal(err)
	}
	return raw
}

func (x *tailFixture) writeFile(name string, raw []byte) {
	x.t.Helper()
	f, err := x.sim.Open(x.t.Context(), name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		x.t.Fatal(err)
	}
	if _, err = f.WriteAt(x.t.Context(), raw, 0); err == nil {
		err = f.Sync(x.t.Context())
	}
	if err = errors.Join(err, f.Close()); err != nil {
		x.t.Fatal(err)
	}
}

func (x *tailFixture) rename(from, to string) {
	x.t.Helper()
	if err := x.sim.Rename(x.t.Context(), from, to); err != nil {
		x.t.Fatal(err)
	}
	if err := x.sim.SyncDir(x.t.Context(), x.c.Stream.Directory()); err != nil {
		x.t.Fatal(err)
	}
}

// damage applies one kind of damage to old (sealed) journal segments.
var damage = map[string]func(x *tailFixture){
	"corrupted": func(x *tailFixture) {
		name := x.closedSegments(1)[0]
		f, err := x.sim.Open(x.t.Context(), name, os.O_RDWR, 0)
		if err != nil {
			x.t.Fatal(err)
		}
		b := []byte{0}
		if _, err = f.ReadAt(x.t.Context(), b, 200); err == nil {
			b[0] ^= 0x5a
			_, err = f.WriteAt(x.t.Context(), b, 200)
		}
		if err = errors.Join(err, f.Sync(x.t.Context()), f.Close()); err != nil {
			x.t.Fatal(err)
		}
	},
	"truncated": func(x *tailFixture) {
		name := x.closedSegments(1)[0]
		f, err := x.sim.Open(x.t.Context(), name, os.O_RDWR, 0)
		if err != nil {
			x.t.Fatal(err)
		}
		size := int64(len(x.readFile(name)))
		if err = errors.Join(f.Truncate(x.t.Context(), size-17), f.Sync(x.t.Context()), f.Close()); err != nil {
			x.t.Fatal(err)
		}
	},
	"replaced": func(x *tailFixture) {
		name := x.closedSegments(1)[0]
		raw := x.readFile(name)
		raw[len(raw)/2] ^= 0x01
		x.writeFile(name+".new", raw)
		x.rename(name+".new", name)
	},
	"reordered": func(x *tailFixture) {
		closed := x.closedSegments(2)
		a, b := closed[0], closed[1]
		x.rename(a, a+".swap")
		x.rename(b, a)
		x.rename(a+".swap", b)
	},
}

// TestCommitTailOpenVerifiesCompletely: open and restart verify the whole
// journal before the first serve, and refuse damaged old bytes.
func TestCommitTailOpenVerifiesCompletely(t *testing.T) {
	x := newTailFixture(t, PrefixCheck{})
	x.commits(1, 40)
	if x.complete() != 1 {
		t.Fatalf("%d complete verifications after 40 commits, want only the one at open", x.complete())
	}
	journal := int64(0)
	for _, name := range x.segments() {
		journal += int64(len(x.readFile(path.Join(x.c.Stream.Directory(), name))))
	}
	before := x.src.bytes.Load()
	if err := x.restart(false); err != nil {
		t.Fatal(err)
	}
	if read := x.src.bytes.Load() - before; read < journal {
		t.Fatalf("restart read %d journal bytes, want the whole journal (%d) at least", read, journal)
	}
	if x.complete() != 1 || !x.tailValid() {
		t.Fatal("restart did not start from a complete verification")
	}
	x.reopen(content(40))
	damage["corrupted"](x)
	if err := x.restart(false); err == nil {
		t.Fatal("restart served a damaged journal")
	}
}

// TestCommitTailReadErrorVerifiesCompletely: a read-back error on a healthy
// commit falls back to the complete verification, which then succeeds.
func TestCommitTailReadErrorVerifiesCompletely(t *testing.T) {
	x := newTailFixture(t, PrefixCheck{})
	x.commits(1, 20)
	x.src.read.Store(true)
	x.writeCommit(x.handle, 21)
	if x.complete() != 2 || !x.tailValid() {
		t.Fatalf("complete verifications %d (want 2), tail valid %v", x.complete(), x.tailValid())
	}
	x.commits(22, 30)
	if x.complete() != 2 {
		t.Fatal("the rebuilt tail was not continued")
	}
	x.data(x.handle, content(30))
}

// TestCommitTailAppendAndSyncErrorsFailClosed: an append or sync error
// blocks the service and invalidates the tail; the next open verifies
// completely and serves the last durable state.
func TestCommitTailAppendAndSyncErrorsFailClosed(t *testing.T) {
	for _, fault := range []string{"append", "sync"} {
		t.Run(fault, func(t *testing.T) {
			x := newTailFixture(t, PrefixCheck{})
			x.commits(1, 20)
			if fault == "append" {
				x.src.write.Store(true)
			} else {
				x.src.sync.Store(true)
			}
			x.writeExpect(21, fsapi.IO)
			if x.service.State() != Blocked || x.tailValid() {
				t.Fatalf("state %v, tail valid %v; want blocked and invalid", x.service.State(), x.tailValid())
			}
			if err := x.restart(true); err != nil {
				t.Fatal(err)
			}
			x.reopen(content(20))
		})
	}
}

// TestCommitTailIdentityAndSizeChecked: a tail segment replaced by a copy
// (another file identity) makes the next commit verify completely, which
// refuses it: the writer appended to the old file, so the copy lacks the new
// frames. Bytes past the verified tail that are no frame likewise lead to the
// complete verification, which fails closed.
func TestCommitTailIdentityAndSizeChecked(t *testing.T) {
	t.Run("identity", func(t *testing.T) {
		x := newTailFixture(t, PrefixCheck{})
		x.commits(1, 5)
		var open string
		for _, name := range x.segments() {
			if strings.HasSuffix(name, "-open.hfj") {
				open = path.Join(x.c.Stream.Directory(), name)
			}
		}
		x.service.sourceCut.Lock()
		raw := x.readFile(open)
		x.writeFile(open+".copy", raw)
		x.rename(open+".copy", open)
		x.service.sourceCut.Unlock()
		code := x.request(fsapi.Command{Operation: fsapi.Write, Handle: x.handle, Data: content(6)}).Code
		if x.complete() != 2 || code == fsapi.OK || x.service.State() != Blocked {
			t.Fatalf("complete verifications %d (want 2), write %v, state %v: want the identity change verified completely and refused", x.complete(), code, x.service.State())
		}
	})
	t.Run("size", func(t *testing.T) {
		x := newTailFixture(t, PrefixCheck{})
		x.commits(1, 5)
		var open string
		for _, name := range x.segments() {
			if strings.HasSuffix(name, "-open.hfj") {
				open = path.Join(x.c.Stream.Directory(), name)
			}
		}
		x.service.sourceCut.Lock()
		f, err := x.sim.Open(t.Context(), open, os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		size := int64(len(x.readFile(open)))
		if _, err = f.WriteAt(t.Context(), make([]byte, 64<<10), size+4096); err != nil {
			t.Fatal(err)
		}
		_ = f.Close()
		x.service.sourceCut.Unlock()
		x.writeExpect(6, fsapi.IO)
		if x.complete() != 2 || x.service.State() != Blocked {
			t.Fatalf("complete verifications %d (want 2), state %v (want blocked)", x.complete(), x.service.State())
		}
	})
}

// TestCommitTailWriterOrAuthorityChange: a tail verified for another writer
// or authority is not continued (takeover).
func TestCommitTailWriterOrAuthorityChange(t *testing.T) {
	t.Run("writer", func(t *testing.T) {
		x := newTailFixture(t, PrefixCheck{})
		x.commits(1, 5)
		s := x.service
		s.sourceCut.Lock()
		if err := s.writer.Close(); err != nil {
			t.Fatal(err)
		}
		options := s.config.Segment
		options.GroupCommit = true
		options.Structural = func(uint64) record.Header { id, _ := s.newUUID(); return s.header(id) }
		options.NewSegment = func() fsapi.UUID { id, _ := s.newUUID(); return id }
		w, err := segment.NewWriter(t.Context(), s.config.Source, s.config.Stream, options)
		if err != nil {
			t.Fatal(err)
		}
		s.writer = w
		s.sourceCut.Unlock()
		x.commits(6, 7)
		if x.complete() != 2 {
			t.Fatalf("complete verifications %d, want 2 (new writer)", x.complete())
		}
		x.data(x.handle, content(7))
	})
	t.Run("authority", func(t *testing.T) {
		x := newTailFixture(t, PrefixCheck{})
		x.commits(1, 5)
		s := x.service
		s.sourceCut.Lock()
		s.config.Authority.CoordinatorTerm++
		s.sourceCut.Unlock()
		x.commits(6, 7)
		if x.complete() != 2 {
			t.Fatalf("complete verifications %d, want 2 (new authority)", x.complete())
		}
		x.data(x.handle, content(7))
	})
}

// TestCommitTailCheckpointVerifiesCompletely: the restart checkpoint
// (SuspendControlled) rereads and compares the whole journal, so it refuses
// damaged old bytes although the commit tail would continue.
func TestCommitTailCheckpointVerifiesCompletely(t *testing.T) {
	x := newTailFixture(t, PrefixCheck{})
	x.commits(1, 30)
	damage["corrupted"](x)
	x.commits(31, 32)
	if x.complete() != 1 {
		t.Fatal("old damage reached the commit path (it should only be found by complete checks)")
	}
	if _, err := x.service.SuspendControlled(t.Context(), 4<<20); err == nil {
		t.Fatal("checkpoint captured over a damaged journal prefix")
	}
}

// TestCommitTailDamageFound: corrupted, truncated, replaced and reordered old
// segments are found by the background check (fail closed, within two
// passes on an idle volume) and by the complete verification at open.
func TestCommitTailDamageFound(t *testing.T) {
	const pass = 200 * time.Millisecond
	for _, kind := range []string{"corrupted", "truncated", "replaced", "reordered"} {
		t.Run(kind, func(t *testing.T) {
			x := newTailFixture(t, PrefixCheck{Pass: pass, PieceBytes: 1024})
			x.commits(1, 40)
			// Two passes are counted in pieces read, not in wall time: on a loaded
			// machine the check may get no CPU for longer than any pass takes.
			_, pieces := x.service.passSize()
			from, err := watchReads(&x.service.tail)
			if err != nil {
				t.Fatal(err)
			}
			damage[kind](x)
			found, err := from.until(func() bool { return x.service.State() == Blocked }, func(read int64) bool { return read > 2*pieces+2 })
			if err != nil {
				t.Fatalf("background check did not find %s old segment: %v (a pass has %d pieces)", kind, err, pieces)
			}
			t.Logf("%s found by the background check after %v, %d pieces read (pass %v, %d pieces)", kind, found.took, found.read, pass, pieces)
			if s := x.service.Status(); s.WaitReason != "journal-prefix-check-failed" || x.service.tail.failure.Load() == nil {
				t.Fatalf("status %+v", s)
			}
			r := fsapi.NewRequest(fsapi.Cred{UID: 1000, GID: 1001})
			if err := x.service.Dispatch(t.Context(), r, fsapi.Command{Operation: fsapi.Write, Mount: x.c.Storage.Volume, Handle: x.handle, Generation: x.c.Workspace.ID, Data: content(41)}); !errors.Is(err, fsapi.Unavailable) {
				t.Fatalf("write after a failed check: %v, want unavailable", err)
			}
			if err := x.restart(false); err == nil {
				t.Fatalf("complete verification served a %s journal", kind)
			}
		})
	}
}

// TestPrefixCheckIdleAndUnderLoad: on an idle volume a full pass completes
// within its period and rereads the whole journal; while commands run or
// wait the check reads at most one piece per BusyInterval (the guaranteed
// share), and passes on.
func TestPrefixCheckIdleAndUnderLoad(t *testing.T) {
	const pass = 200 * time.Millisecond
	const share = 50 * time.Millisecond
	x := newTailFixture(t, PrefixCheck{Pass: pass, PieceBytes: 1024, BusyInterval: share})
	x.commits(1, 40)
	journal := x.journalBytes()
	tail := &x.service.tail
	passes, before := tail.passes.Load(), x.src.bytes.Load()
	if !waitFor(func() bool { return tail.passes.Load() >= passes+2 }, progressHang) {
		t.Fatal("no complete background pass on an idle volume")
	}
	if took, _, err := passWithin(tail, func(int64) time.Duration { return 2*pass + 3*time.Second }); err != nil {
		t.Fatalf("on an idle volume: %v (%v)", err, took)
	}
	if read := x.src.bytes.Load() - before; read < journal {
		t.Fatalf("a full pass read %d bytes, journal is %d", read, journal)
	}
	tail.busy.Add(1)
	passes = tail.passes.Load()
	// A piece that was let go before the volume was busy may still be on its way
	// to the counter. After the first share all are shares.
	first := tail.shares.Load()
	if !waitFor(func() bool { return tail.shares.Load() > first }, progressHang) {
		t.Fatal("the check read nothing on a busy volume")
	}
	// The time spans both looks at the counters, so a pause of this goroutine
	// between two of these lines only makes the limit larger, by what is read in
	// it. Two shares of one pass are counted at least share apart, and a new pass
	// may begin with one.
	start := time.Now()
	began, shares, pieces := tail.passes.Load(), tail.shares.Load(), tail.pieces.Load()
	time.Sleep(3 * pass)
	if !waitFor(func() bool { return tail.shares.Load() > shares }, progressHang) {
		t.Fatal("the check read no more on a busy volume")
	}
	read := tail.pieces.Load() - pieces // first: a share is counted before its piece
	shared := tail.shares.Load() - shares
	ended := tail.passes.Load() - began
	elapsed := time.Since(start)
	if limit := int64(elapsed/share) + 1 + int64(ended); shared > limit || read > shared+1 {
		t.Fatalf("busy for %v and %d ends of a pass: the check read %d pieces, %d of them as shares; want 1..%d, and only shares", elapsed, ended, read, shared, limit)
	}
	tail.busy.Add(-1)
	if !waitFor(func() bool { return tail.passes.Load() > passes }, progressHang) {
		t.Fatal("background check did not pass on after load")
	}
	if x.service.State() != Serving {
		t.Fatal("a healthy journal failed the background check")
	}
}

func (x *tailFixture) journalBytes() int64 {
	journal := int64(0)
	for _, name := range x.segments() {
		journal += int64(len(x.readFile(path.Join(x.c.Stream.Directory(), name))))
	}
	return journal
}

// load runs writers that write and sync without pause, so commands are
// always running or queued, until the returned stop is called. commits
// counts synced commits; stop returns it.
func (x *tailFixture) load(writers int) (commits *atomic.Int64, stop func() int64) {
	ctx, cancel := context.WithCancel(x.t.Context())
	commits = new(atomic.Int64)
	var wg sync.WaitGroup
	for w := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 1000 * (w + 1); ctx.Err() == nil; i++ {
				for _, c := range []fsapi.Command{
					{Operation: fsapi.Write, Data: content(i)},
					{Operation: fsapi.Sync, Durability: fsapi.FileDurability},
				} {
					c.Mount, c.Handle, c.Generation = x.c.Storage.Volume, x.handle, x.c.Workspace.ID
					r := fsapi.NewRequest(fsapi.Cred{UID: 1000, GID: 1001})
					if x.service.Dispatch(ctx, r, c) != nil {
						return
					}
					result, err := r.Completion().Wait(ctx)
					if err != nil {
						return
					}
					if c.Operation == fsapi.Sync && result.Code == fsapi.OK {
						commits.Add(1)
					}
				}
			}
		}()
	}
	return commits, func() int64 { cancel(); wg.Wait(); return commits.Load() }
}

// newLoadFixture is a tail fixture whose history limits (default 4096
// frames) do not stop a load of a few thousand commits per second.
func newLoadFixture(t *testing.T, check PrefixCheck) *tailFixture {
	f := setup(t, "sim")
	x := &tailFixture{fixture: f, sim: f.c.Source.(*vfs.Simulator)}
	x.src = &faultSource{Filesystem: f.c.Source}
	f.c.Source = x.src
	f.c.PrefixCheck = check
	f.c.Apply.MaxFrames, f.c.Apply.MaxBytes = 1<<20, 1<<30
	f.start()
	r := f.create(f.c.Storage.Root, "f")
	x.handle, x.object = r.Handle, r.Attr.Object
	return x
}

// passBound is the stated full-pass time under load for a pass of pieces
// pieces, plus slack for a loaded test host.
func passBound(c PrefixCheck, pieces int64) time.Duration {
	return max(c.Pass, time.Duration(pieces)*c.BusyInterval) + c.BusyInterval + time.Second
}

// rising waits for commits to grow past from: the load is still running. A
// load that has stopped commits nothing however long one waits.
func rising(commits *atomic.Int64, from int64) bool {
	return waitFor(func() bool { return commits.Load() > from }, progressHang)
}

// passWithin returns the time and the pieces of the latest pass, if it took at
// most bound(pieces). If it took longer it looks at the next two: a check that is
// too slow is so in every pass, a pause of the machine is in one.
func passWithin(tail *commitTail, bound func(pieces int64) time.Duration) (took time.Duration, pieces int64, err error) {
	for look := 1; ; look++ {
		pass := tail.passes.Load()
		took, pieces = time.Duration(tail.lastTook.Load()), tail.lastPieces.Load()
		if took <= bound(pieces) {
			return took, pieces, nil
		}
		if look == 3 {
			return took, pieces, fmt.Errorf("three passes were too slow, the last took %v, bound %v (%d pieces at its start)", took, bound(pieces), pieces)
		}
		if !waitFor(func() bool { return tail.passes.Load() > pass }, progressHang) {
			return took, pieces, fmt.Errorf("no further pass in %v", progressHang)
		}
	}
}

// readsSeen is what the background check read while a test waited on it.
type readsSeen struct {
	took         time.Duration
	read, shared int64 // pieces read, and of those read under load
	// lastShared: a piece among the last reads before done was read under
	// load (taken by the guaranteed share).
	lastShared bool
}

// progress measures the background check by the pieces it reads, not by
// wall time.
type progress struct {
	tail  *commitTail
	from  readSample
	start time.Time
}

type readSample struct{ shares, pieces int64 }

// progressHang only stops a run that makes no progress at all; the bounds
// are counted in pieces read.
const progressHang = 30 * time.Second

// watchReads starts counting reads. The check counts a piece before it reads
// it, so the piece counted last may still be read after this returns; it
// waits for one more piece and counts from before it, so a read under way
// when the caller acts next is counted.
func watchReads(t *commitTail) (progress, error) {
	pr := progress{tail: t, start: time.Now()}
	pr.from = pr.look()
	if !waitFor(func() bool { return t.pieces.Load() > pr.from.pieces }, progressHang) {
		return pr, fmt.Errorf("the check read nothing in %v", progressHang)
	}
	return pr, nil
}

// look samples both counters while no piece is counted between them.
func (pr progress) look() readSample {
	for {
		p := pr.tail.pieces.Load()
		s := pr.tail.shares.Load()
		if pr.tail.pieces.Load() == p {
			return readSample{s, p}
		}
	}
}

// until polls until done and returns the reads since watchReads. It fails
// when over(pieces read) holds first. lastShared compares the final counters
// with a sample taken at least two reads before the end: a share counted just
// ahead of its piece can then only shift one read across the sample.
func (pr progress) until(done func() bool, over func(read int64) bool) (readsSeen, error) {
	from, start := pr.from, pr.start
	look := pr.look
	seen := []readSample{from}
	for !done() {
		now := look()
		if read := now.pieces - from.pieces; over(read) {
			return readsSeen{}, fmt.Errorf("not done after %d pieces read (%d under load) in %v",
				read, now.shares-from.shares, time.Since(start))
		}
		if time.Since(start) > progressHang {
			return readsSeen{}, fmt.Errorf("not done after %v (%d pieces read, %d under load)",
				progressHang, now.pieces-from.pieces, now.shares-from.shares)
		}
		if now.pieces != seen[len(seen)-1].pieces {
			seen = append(seen, now)
		}
		time.Sleep(2 * time.Millisecond)
	}
	end := look()
	window := from
	for _, s := range seen {
		if s.pieces <= end.pieces-2 {
			window = s
		}
	}
	return readsSeen{
		took:       time.Since(start),
		read:       end.pieces - from.pieces,
		shared:     end.shares - from.shares,
		lastShared: end.shares > window.shares,
	}, nil
}

// TestPrefixCheckUnderSteadyLoad (f55 reviews 1 and 2): sixteen writers keep
// commands running or queued for the whole test (the history limits are
// raised so they never block the service). The guaranteed share still
// completes full passes within max(Pass, pieces*BusyInterval)+BusyInterval,
// pieces counted at the start of the pass, and finds a damaged old segment
// while the load still runs; while commands run or wait it reads at most one
// piece per BusyInterval, however large the journal.
func TestPrefixCheckUnderSteadyLoad(t *testing.T) {
	const pass = 200 * time.Millisecond
	const share = 20 * time.Millisecond
	const piece = 16 << 10
	check := PrefixCheck{Pass: pass, PieceBytes: piece, BusyInterval: share}
	t.Run("passes", func(t *testing.T) {
		x := newLoadFixture(t, check)
		x.commits(1, 40)
		tail := &x.service.tail
		commits, stop := x.load(16)
		defer stop()
		// The pass running when the load started may have begun idle: wait
		// for it, then time the next one, which runs entirely under load.
		passes := tail.passes.Load()
		if !waitFor(func() bool { return tail.passes.Load() > passes }, 30*time.Second) {
			t.Fatal("no pass completed under steady load")
		}
		// The time spans both looks at the counters: see TestPrefixCheckIdleAndUnderLoad.
		start := time.Now()
		passes, shares, before := tail.passes.Load(), tail.shares.Load(), commits.Load()
		if !waitFor(func() bool { return tail.passes.Load() > passes }, 30*time.Second) {
			t.Fatal("no second pass completed under steady load")
		}
		shared, done := tail.shares.Load()-shares, commits.Load()
		ended := tail.passes.Load() - passes
		window := time.Since(start)
		took, pieces, slow := passWithin(tail, func(pieces int64) time.Duration { return passBound(check, pieces) })
		if !rising(commits, done) || x.service.State() != Serving {
			t.Fatalf("the load had stopped when the pass ended (state %v, %+v)", x.service.State(), x.service.Status())
		}
		if slow != nil {
			t.Fatalf("full passes under load: %v", slow)
		}
		// Each pass may begin with a share: 2 for the one pass that was waited for.
		if limit := int64(window/share) + 1 + int64(ended); shared > limit || shared == 0 {
			t.Fatalf("read %d pieces under load in %v, want 1..%d", shared, window, limit)
		}
		n := done - before
		t.Logf("pass under load: %v for %d pieces of %d bytes; in %v, %d commits, %d pieces read under load, %.0f bytes per commit",
			took, pieces, piece, window, n, shared, float64(shared*piece)/float64(max(n, 1)))
	})
	t.Run("damage", func(t *testing.T) {
		x := newLoadFixture(t, check)
		x.commits(1, 40)
		tail := &x.service.tail
		if !waitFor(func() bool { return tail.passes.Load() > 0 }, progressHang) {
			t.Fatal("no idle pass completed")
		}
		commits, stop := x.load(16)
		defer stop()
		time.Sleep(pass / 2)
		if !waitFor(func() bool { return commits.Load() > 0 }, 30*time.Second) {
			t.Fatal("the load committed nothing")
		}
		_, pieces := x.service.passSize()
		from, err := watchReads(tail)
		if err != nil {
			t.Fatal(err)
		}
		damage["corrupted"](x)
		// The bounds count progress, not wall time (task 465: on a host shared
		// with other CPU-heavy tests a commit gap or a pass can stretch, and
		// commits arrive in bursts). The damaged old segment is found within
		// two passes of reads, and the last reads before it was found were
		// guaranteed shares: commands ran or waited when they were taken, so
		// the load still ran. Without the share no piece is read under load.
		before := commits.Load()
		found, err := from.until(func() bool { return x.service.State() == Blocked },
			func(read int64) bool { _, p := x.service.passSize(); return read > 2*max(p, pieces)+2 })
		if err != nil {
			t.Fatalf("corrupted segment not found under load: %v (%d pieces at the damage)", err, pieces)
		}
		if s := x.service.Status(); s.WaitReason != "journal-prefix-check-failed" {
			t.Fatalf("blocked by %q, want journal-prefix-check-failed", s.WaitReason)
		}
		if found.shared == 0 || !found.lastShared {
			t.Fatalf("damage not found under load: %d of %d pieces read under load, last reads under load %v",
				found.shared, found.read, found.lastShared)
		}
		t.Logf("corrupted segment found under load after %v: %d pieces read (%d under load), %d commits, %d pieces at the damage",
			found.took, found.read, found.shared, commits.Load()-before, pieces)
	})
}

// TestCommitTailCrashBetweenStages: a crash between append, sync, read-back
// and advance recovers, by complete verification, the same state: the
// last synced commit, and the new one only once it was synced.
func TestCommitTailCrashBetweenStages(t *testing.T) {
	for _, stage := range []string{"appended", "synced", "read-back", "advanced"} {
		t.Run(stage, func(t *testing.T) {
			x := newTailFixture(t, PrefixCheck{})
			x.commits(1, 20)
			var armed atomic.Bool
			armed.Store(true)
			x.service.tail.stage = func(s string) error {
				if s == stage && armed.CompareAndSwap(true, false) {
					return errInjected
				}
				return nil
			}
			x.writeExpect(21, fsapi.IO)
			if x.service.State() != Blocked || x.tailValid() {
				t.Fatal("crash point did not fail closed")
			}
			if err := x.restart(true); err != nil {
				t.Fatal(err)
			}
			want := content(21)
			if stage == "appended" {
				want = content(20)
			}
			x.reopen(want)
			x.commits(22, 23)
			if err := x.restart(true); err != nil {
				t.Fatal(err)
			}
			x.reopen(content(23))
		})
	}
}

func waitFor(cond func() bool, limit time.Duration) bool {
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return cond()
}
