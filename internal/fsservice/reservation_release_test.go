package fsservice

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"strings"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Task vb5: every crash point of the removal of reservation files, and what
// the removal must not free (docs/spec/Durability part 2, "Removal of
// reservation files"). A simulator crash drops every unsynced name.

// reservationFiles are the names in the reservation root.
func reservationFiles(t *testing.T, f *fixture) []string {
	t.Helper()
	dir, err := f.c.Reservations.OpenDir(t.Context(), ".")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dir.Close() }()
	var names []string
	for {
		page, err := dir.ReadDir(t.Context(), 64)
		for _, e := range page {
			names = append(names, e.Name)
		}
		if err == io.EOF {
			return names
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

func wantFiles(t *testing.T, f *fixture, when string, want int) {
	t.Helper()
	if got := reservationFiles(t, f); len(got) != want {
		t.Fatalf("%s: %d reservation files %v, want %d", when, len(got), got, want)
	}
}

func (f *fixture) stop() {
	f.t.Helper()
	if err := f.service.Close(); err != nil {
		f.t.Fatal(err)
	}
	f.service = nil
}

// failAt makes the nth hit of point return an error, on the volume's next
// start and the service it opens.
func failAt(t *testing.T, f *fixture, point failpoint.Name, nth uint64) *failpoint.Activation {
	t.Helper()
	reg, ctl := failpoint.NewForTesting()
	a, err := ctl.Enable(point, failpoint.Rule{Action: failpoint.ReturnError, Nth: nth, Err: errors.New("stop at " + string(point))})
	if err != nil {
		t.Fatal(err)
	}
	f.c.Storage.Failpoints = reg
	return a
}

// createAny creates one file, directory or symlink.
func createAny(f *fixture, op fsapi.Operation, name string) fsapi.Result {
	c := fsapi.Command{Operation: op, Parent: f.c.Storage.Root, Name: name, Mode: 0o755}
	switch op {
	case fsapi.Create:
		c.Flags = fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}
	case fsapi.SymlinkOp:
		c.Mode, c.Data = 0, []byte("target")
	}
	return f.request(c)
}

// lookup requires that name is the object id.
func (f *fixture) lookup(name string, id fsapi.ObjectID) {
	f.t.Helper()
	if r := f.ok(fsapi.Command{Operation: fsapi.Lookup, Parent: f.c.Storage.Root, Name: name}); r.Attr.Object != id {
		f.t.Fatalf("%s is %v, want %v", name, r.Attr.Object, id)
	}
}

// TestReservationRemovedAfterEveryCreate: no file outlives its create, of
// each kind, on both backends.
func TestReservationRemovedAfterEveryCreate(t *testing.T) {
	for _, backend := range []string{"os", "sim"} {
		t.Run(backend, func(t *testing.T) {
			f := setup(t, backend)
			f.start()
			for _, op := range []fsapi.Operation{fsapi.Create, fsapi.Mkdir, fsapi.SymlinkOp} {
				if r := createAny(f, op, fmt.Sprint(op)); r.Code != fsapi.OK {
					t.Fatal(op, r.Code)
				}
				wantFiles(t, f, fmt.Sprint(op), 0)
			}
			if n := len(f.service.reserved); n != 0 {
				t.Fatalf("%d reservations still counted", n)
			}
		})
	}
}

// TestReservationLiveRemovalCrashPoints crashes at each step of a create's
// reservation. The error at the point stops exactly there; the crash then
// drops what no sync covered.
func TestReservationLiveRemovalCrashPoints(t *testing.T) {
	cases := []struct {
		point         failpoint.Name
		code          fsapi.Errno
		before, after int // files before and after the crash
	}{
		// The unlink did not happen: the create stands, the file stays.
		{failpoint.ReservationBeforeRemove, fsapi.OK, 1, 1},
		// Unlinked, not synced: the crash brings the file back.
		{failpoint.ReservationAfterRemove, fsapi.OK, 0, 1},
		// Reserved and synced, no frame yet: the create is absent.
		{failpoint.ReservationDirSynced, fsapi.IO, 1, 1},
	}
	for _, c := range cases {
		t.Run(string(c.point), func(t *testing.T) {
			f := setup(t, "sim")
			failAt(t, f, c.point, 1)
			f.c.Logf = func(string, ...any) {}
			f.start()
			r := createAny(f, fsapi.Create, "a")
			if r.Code != c.code {
				t.Fatalf("create: %v, want %v", r.Code, c.code)
			}
			if blocked := f.service.State() == Blocked; blocked != (c.code != fsapi.OK) {
				t.Fatalf("blocked %v after %v", blocked, r.Code)
			}
			wantFiles(t, f, "before the crash", c.before)
			f.stop()
			crashAll(f)
			wantFiles(t, f, "after the crash", c.after)
			f.c.Storage.Failpoints = nil
			f.workspace()
			f.start()
			wantFiles(t, f, "after the start", 0)
			if c.code == fsapi.OK {
				f.lookup("a", r.Attr.Object)
				if !f.service.allocations[r.Attr.Object] {
					t.Fatal("the journal's identity can be drawn again")
				}
			} else if got := f.request(fsapi.Command{Operation: fsapi.Lookup, Parent: f.c.Storage.Root, Name: "a"}); got.Code != fsapi.NotFound {
				t.Fatalf("a create without a frame: lookup %v", got.Code)
			}
			// The start synced its removal: nothing brings the file back.
			f.stop()
			crashAll(f)
			wantFiles(t, f, "after the second crash", 0)
			f.workspace()
			f.start()
			if r := createAny(f, fsapi.Create, "b"); r.Code != fsapi.OK {
				t.Fatal(r.Code)
			}
		})
	}
}

// TestReservationJournalCrashPoints crashes between the reservation and the
// synced journal. The file stays while the service is blocked; the next
// start removes it whether the journal kept the create or not.
func TestReservationJournalCrashPoints(t *testing.T) {
	cases := []struct {
		name, point string
		loss        vfs.LossMode
		present     bool // the create survives the crash
	}{
		{"mutation-appended-lost", "after-append", vfs.Lose, false},
		{"mutation-without-commit-kept", "after-append", vfs.Keep, false},
		{"both-lost", "before-sync", vfs.Lose, false},
		{"both-kept", "before-sync", vfs.Keep, true},
		{"synced", "after-sync", vfs.Lose, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := setupMode(t, "sim", vfs.Config{DataLoss: c.loss})
			f.c.Segment.MaximumBytes = 1 << 20
			armed := false
			f.c.Segment.Failpoint = func(point string) error {
				if armed && point == c.point {
					armed = false
					return errors.New("journal boundary")
				}
				return nil
			}
			f.start()
			armed = true
			if r := createAny(f, fsapi.Create, "a"); r.Code != fsapi.IO || f.service.State() != Blocked {
				t.Fatal(r.Code)
			}
			wantFiles(t, f, "blocked", 1)
			name := reservationFiles(t, f)[0]
			f.stop()
			crashAll(f)
			wantFiles(t, f, "after the crash", 1)
			f.workspace()
			f.start()
			wantFiles(t, f, "after the start", 0)
			r := f.request(fsapi.Command{Operation: fsapi.Lookup, Parent: f.c.Storage.Root, Name: "a"})
			if (r.Code == fsapi.OK) != c.present {
				t.Fatalf("lookup %v, want present %v", r.Code, c.present)
			}
			// An identity a retained frame names, committed or not, stays
			// taken; one no frame names is free again.
			text := strings.TrimSuffix(strings.TrimPrefix(name, "allocation-"), ".hfr")
			allocation, err := fsapi.ParseUUID(text)
			if err != nil {
				t.Fatal(err)
			}
			taken := f.service.allocations[fsapi.ObjectID{Home: f.c.Storage.Volume, Allocation: allocation}]
			if want := c.loss == vfs.Keep || c.present; taken != want {
				t.Fatalf("identity taken %v, want %v", taken, want)
			}
		})
	}
}

// leftovers serves a volume with n created files whose reservations were
// planted back, as a volume of an earlier version has them, and stops it.
func leftovers(t *testing.T, backend string, n int) *fixture {
	t.Helper()
	f := setup(t, backend)
	f.c.Segment.MaximumBytes = 1 << 20
	f.start()
	files := map[string][]byte{}
	for i := range n {
		id := f.create(f.c.Storage.Root, fmt.Sprintf("n%d", i)).Attr.Object
		o, err := f.service.applied.Store.Stat(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		files[reservationName(id)] = reservationBytes(id, o.Descriptor.Creation)
	}
	f.stop()
	for name, raw := range files {
		plant(t, f, name, raw)
	}
	// One whose create never reached the journal.
	id := fsapi.ObjectID{Home: f.c.Storage.Volume, Allocation: uid(4242)}
	plant(t, f, reservationName(id), reservationBytes(id, uid(4243)))
	f.workspace()
	return f
}

// TestReservationStartRemovalCrashPoints stops a start at each step of its
// removal, at the first and the last file, crashes and starts again.
func TestReservationStartRemovalCrashPoints(t *testing.T) {
	const files = 4 // three created, one never journaled
	cases := []struct {
		point         failpoint.Name
		nth           uint64
		before, after int
	}{
		{failpoint.ReservationBeforeRemove, 1, files, files},
		{failpoint.ReservationAfterRemove, 1, files - 1, files},
		{failpoint.ReservationBeforeRemove, files, 1, files},
		{failpoint.ReservationAfterRemove, files, 0, files},
		{failpoint.ReservationDirSynced, 1, 0, 0},
	}
	for _, c := range cases {
		t.Run(fmt.Sprintf("%s#%d", c.point, c.nth), func(t *testing.T) {
			f := leftovers(t, "sim", files-1)
			wantFiles(t, f, "planted", files)
			failAt(t, f, c.point, c.nth)
			if _, err := New(t.Context(), f.c); err == nil {
				t.Fatal("the start passed its stopped removal")
			}
			wantFiles(t, f, "stopped", c.before)
			crashAll(f)
			wantFiles(t, f, "after the crash", c.after)
			f.c.Storage.Failpoints = nil
			f.workspace()
			f.start()
			wantFiles(t, f, "after the start", 0)
			for i := range files - 1 {
				f.ok(fsapi.Command{Operation: fsapi.Lookup, Parent: f.c.Storage.Root, Name: fmt.Sprintf("n%d", i)})
			}
			f.stop()
			crashAll(f)
			wantFiles(t, f, "after the second crash", 0)
		})
	}
}

// opLog records the order of the calls the removal depends on.
type opLog struct {
	mu  sync.Mutex
	ops []string
}

func (l *opLog) add(op string) { l.mu.Lock(); l.ops = append(l.ops, op); l.mu.Unlock() }
func (l *opLog) take() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	ops := l.ops
	l.ops = nil
	return ops
}

type loggedFS struct {
	storage.Filesystem
	name string
	log  *opLog
}

func (l loggedFS) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	file, err := l.Filesystem.Open(ctx, name, flag, perm)
	if err != nil {
		return nil, err
	}
	return loggedFile{file, l}, nil
}
func (l loggedFS) Unlink(ctx context.Context, name string) error {
	l.log.add(l.name + " unlink")
	return l.Filesystem.Unlink(ctx, name)
}
func (l loggedFS) SyncDir(ctx context.Context, name string) error {
	l.log.add(l.name + " syncdir")
	return l.Filesystem.SyncDir(ctx, name)
}

type loggedFile struct {
	vfs.File
	l loggedFS
}

func (f loggedFile) WriteAt(ctx context.Context, p []byte, off int64) (int, error) {
	f.l.log.add(f.l.name + " write")
	return f.File.WriteAt(ctx, p, off)
}
func (f loggedFile) Sync(ctx context.Context) error {
	err := f.File.Sync(ctx)
	f.l.log.add(f.l.name + " sync")
	return err
}
func (f loggedFile) DataSync(ctx context.Context) error {
	err := f.File.DataSync(ctx)
	f.l.log.add(f.l.name + " sync")
	return err
}

// TestReservationOrderAndWork: a create unlinks its file only after the
// journal write that names it was synced, and does one unlink and no extra
// directory sync; a start removes all files with one directory sync.
func TestReservationOrderAndWork(t *testing.T) {
	const created = 20
	f := leftovers(t, "sim", created)
	log := &opLog{}
	f.c.Source = loggedFS{f.c.Source, "journal", log}
	f.c.Reservations = loggedFS{f.c.Reservations, "reservation", log}
	f.start()
	count := func(ops []string, op string) (n int) {
		for _, o := range ops {
			if o == op {
				n++
			}
		}
		return n
	}
	ops := log.take()
	if u, s := count(ops, "reservation unlink"), count(ops, "reservation syncdir"); u != created+1 || s != 1 {
		t.Fatalf("start: %d unlinks and %d directory syncs, want %d and 1", u, s, created+1)
	}
	if at := slices.Index(ops, "reservation unlink"); !slices.Contains(ops[:at], "journal sync") {
		t.Fatalf("start: a file was removed before the journal was synced: %v", ops)
	}
	f.create(f.c.Storage.Root, "live")
	ops = log.take()
	if u, s := count(ops, "reservation unlink"), count(ops, "reservation syncdir"); u != 1 || s != 1 {
		t.Fatalf("create: %d unlinks and %d directory syncs, want 1 and 1: %v", u, s, ops)
	}
	at := slices.Index(ops, "reservation unlink")
	write, sync := -1, -1
	for i, op := range ops[:at] {
		switch op {
		case "journal write":
			if write < 0 {
				write = i
			}
		case "journal sync":
			sync = i
		}
	}
	if write < 0 || sync < write {
		t.Fatalf("create: unlinked before its frames were synced: %v", ops)
	}
}

// TestRefusedCreateReleasesReservation: a create a full volume refuses
// leaves no file and nothing in memory, and the service serves on.
func TestRefusedCreateReleasesReservation(t *testing.T) {
	f := setup(t, "sim")
	f.c.Segment.MaximumBytes = 1 << 20
	f.c.Storage.Limits.Objects = 4
	f.c.Limits.Reservations = 8
	f.start()
	n := 0
	for createAny(f, fsapi.Create, fmt.Sprint("n", n)).Code == fsapi.OK {
		if n++; n > 10 {
			t.Fatal("fixture: the volume does not fill")
		}
	}
	allocations, ids := len(f.service.allocations), len(f.service.ids)
	for i := range 20 {
		if r := createAny(f, fsapi.Create, fmt.Sprint("refused", i)); r.Code != fsapi.NoSpace {
			t.Fatal(r.Code)
		}
	}
	wantFiles(t, f, "after refused creates", 0)
	if f.service.State() != Serving || len(f.service.allocations) != allocations || len(f.service.ids) != ids {
		t.Fatalf("state %v, %d allocations (were %d), %d ids (were %d)", f.service.State(), len(f.service.allocations), allocations, len(f.service.ids), ids)
	}
	f.stop()
	f.workspace()
	f.start()
	f.ok(fsapi.Command{Operation: fsapi.Unlink, Parent: f.c.Storage.Root, Name: "n0"})
}

// TestFailedUnlinkKeepsCounting: a create whose unlink fails succeeds; the
// file counts against the limit until the next start removes it.
func TestFailedUnlinkKeepsCounting(t *testing.T) {
	f := setup(t, "sim")
	f.c.Segment.MaximumBytes = 1 << 20
	f.c.Limits.Reservations = 2
	logged := 0
	f.c.Logf = func(format string, _ ...any) {
		if strings.Contains(format, "kept until the next start") {
			logged++
		}
	}
	failing := &failingUnlink{Filesystem: f.c.Reservations, fail: true}
	f.c.Reservations = failing
	f.start()
	f.create(f.c.Storage.Root, "a")
	f.create(f.c.Storage.Root, "b")
	if r := createAny(f, fsapi.Create, "c"); r.Code != fsapi.NoSpace || logged != 2 || f.service.State() != Serving {
		t.Fatalf("create %v, %d log lines, state %v", r.Code, logged, f.service.State())
	}
	wantFiles(t, f, "unlinks failed", 2)
	f.stop()
	f.workspace()
	if _, err := New(t.Context(), f.c); err == nil {
		t.Fatal("a start that cannot remove a file served")
	}
	failing.fail = false
	f.workspace()
	f.start()
	wantFiles(t, f, "after the start", 0)
	f.create(f.c.Storage.Root, "c")
}

type failingUnlink struct {
	storage.Filesystem
	fail bool
}

func (f *failingUnlink) Unlink(ctx context.Context, name string) error {
	if f.fail {
		return errors.New("injected unlink failure")
	}
	return f.Filesystem.Unlink(ctx, name)
}

// TestTrimmedIdentityIsNotDrawnAgain: with Trim on neither a file nor a
// retained frame names an old identity. The catalog still does, live or
// retired, also after a restart, and reserve asks it.
func TestTrimmedIdentityIsNotDrawnAgain(t *testing.T) {
	f := setup(t, "os")
	roomyConfig(&f.c, true)
	f.start()
	live := f.create(f.c.Storage.Root, "live").Attr.Object
	gone := f.create(f.c.Storage.Root, "gone")
	f.ok(fsapi.Command{Operation: fsapi.Unlink, Parent: f.c.Storage.Root, Name: "gone"})
	f.ok(fsapi.Command{Operation: fsapi.Release, Handle: gone.Handle})
	f.ok(fsapi.Command{Operation: fsapi.Forget, Object: gone.Attr.Object, Count: 1})
	for i := range 150 {
		if code := createAndRemove(f, i); code != fsapi.OK {
			t.Fatal(code)
		}
	}
	if n := len(f.service.allocations); n > 1 {
		t.Fatalf("%d identities in memory after 152 creates with Trim on, want the root's", n)
	}
	f.restart()
	if storage.MarkSequence(f.service.Trim().Anchor) == 0 {
		t.Fatal("fixture: nothing was trimmed")
	}
	fresh := uid(31001)
	s := f.service
	for _, id := range []fsapi.ObjectID{live, gone.Attr.Object} {
		if s.allocations[id] {
			t.Fatal("fixture: a retained frame names the old identity")
		}
	}
	// The worker is idle: draw the two old identities, then a fresh one.
	random := s.config.Random
	s.config.Random = bytes.NewReader(slices.Concat(live.Allocation[:], gone.Attr.Object.Allocation[:], fresh[:]))
	id, err := s.reserve(t.Context(), uid(31002))
	s.config.Random = random
	if err != nil || id.Allocation != fresh {
		t.Fatalf("reserve = %v, %v; want the fresh identity %v", id, err, fresh)
	}
}

// TestNormalModeKeepsReservations: with a Protocol a partner may hold a
// frame the local journal lost, so nothing is removed, live or at start.
func TestNormalModeKeepsReservations(t *testing.T) {
	f := setup(t, "sim")
	f.c.Segment.MaximumBytes = 1 << 20
	f.c.Validation = nil
	f.c.Protocol = &contractProtocol{}
	f.c.Permissions = allowPolicy()
	f.start()
	f.create(f.c.Storage.Root, "a")
	f.create(f.c.Storage.Root, "b")
	wantFiles(t, f, "live", 2)
	f.c.Selection = cloneSelection(f.service.selection)
	f.stop()
	f.workspace()
	f.start()
	wantFiles(t, f, "after a start", 2)
}
