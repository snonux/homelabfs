package fsservice

import (
	"context"
	"fmt"
	"io/fs"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/workstats"
)

// Task ec5: Status.History shows how far a volume is from the limits at which
// 2c5 refuses growth. The numbers are running ones; these tests recount them.

// recounted is what the files, the index and the worker's own sets hold,
// by the name of the limit.
func recounted(f *fixture) map[string]int64 {
	f.t.Helper()
	s := f.service
	totals, err := s.applied.Store.VerifyIndex(f.t.Context())
	if err != nil {
		f.t.Fatal(err)
	}
	s.sourceCut.Lock()
	defer s.sourceCut.Unlock()
	r, err := segment.Recover(f.t.Context(), s.config.Source, s.config.Stream, s.recovery())
	if err != nil {
		f.t.Fatal(err)
	}
	var bytes int64
	for _, one := range r.Segments {
		bytes += one.Size
	}
	owed, err := s.owed(uid(9999), nil)
	if err != nil {
		f.t.Fatal(err)
	}
	files := 0
	dir, err := s.config.Reservations.OpenDir(f.t.Context(), ".")
	if err != nil {
		f.t.Fatal(err)
	}
	defer func() { _ = dir.Close() }()
	page, _ := dir.ReadDir(f.t.Context(), 1000) // io.EOF with the last page
	for _, e := range page {
		if e.Info.Mode&fs.ModeDir == 0 {
			files++
		}
	}
	return map[string]int64{
		"operations":   int64(totals.Receipts) + owed.effects,
		"frames":       int64(r.Next-r.Segments[0].Open.First) + owed.frames,
		"bytes":        bytes + owed.bytes,
		"segments":     int64(len(r.Segments)),
		"reservations": int64(files),
	}
}

// historyOf is the reported use by limit.
func historyOf(f *fixture) map[string]int64 {
	f.t.Helper()
	h := f.service.Status().History
	if h == nil {
		f.t.Fatal("no history use reported")
	}
	use := map[string]int64{}
	for _, l := range h.Limits {
		use[l.Name] = l.Use
	}
	return use
}

func limitOf(f *fixture, name string) HistoryLimit {
	f.t.Helper()
	for _, l := range f.service.Status().History.Limits {
		if l.Name == name {
			return l
		}
	}
	f.t.Fatalf("limit %q is not reported", name)
	return HistoryLimit{}
}

func wantRecount(f *fixture, when string) {
	f.t.Helper()
	want := recounted(f)
	if got := historyOf(f); fmt.Sprint(got) != fmt.Sprint(want) {
		f.t.Fatalf("%s: reported %v, recounted %v", when, got, want)
	}
}

// historyWorkload is a mix of commands that journal, that only read, and that
// are refused. after runs behind each one.
func historyWorkload(f *fixture, after func(string)) {
	f.t.Helper()
	root := f.c.Storage.Root
	step := func(name string, c fsapi.Command) fsapi.Result {
		f.t.Helper()
		r := f.ok(c)
		after(name)
		return r
	}
	flags := fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}
	a := step("create", fsapi.Command{Operation: fsapi.Create, Parent: root, Name: "a", Mode: 0o666, Flags: flags})
	step("write", fsapi.Command{Operation: fsapi.Write, Handle: a.Handle, Data: make([]byte, 700)})
	d := step("mkdir", fsapi.Command{Operation: fsapi.Mkdir, Parent: root, Name: "d", Mode: 0o777})
	step("getattr", fsapi.Command{Operation: fsapi.Getattr, Object: root})
	assertCode(f.t, f.request(fsapi.Command{Operation: fsapi.Mkdir, Parent: root, Name: "d", Mode: 0o777}), fsapi.Exists)
	after("refused mkdir")
	step("rename", fsapi.Command{Operation: fsapi.RenameOp, Parent: root, Name: "a", Destination: root, NewName: "b"})
	step("unlink while open", fsapi.Command{Operation: fsapi.Unlink, Parent: root, Name: "b"})
	step("release", fsapi.Command{Operation: fsapi.Release, Handle: a.Handle})
	step("last forget", fsapi.Command{Operation: fsapi.Forget, Object: a.Attr.Object, Count: 1})
	step("rmdir", fsapi.Command{Operation: fsapi.Rmdir, Parent: root, Name: "d"})
	step("forget the directory", fsapi.Command{Operation: fsapi.Forget, Object: d.Attr.Object, Count: 1})
}

func TestHistoryUseEqualsARecount(t *testing.T) {
	f := setup(t, "sim")
	f.c.ReportHistory = true
	f.c.Segment.MaximumBytes = 4 << 10 // some rotations on the way
	f.c.Reclamation = localPolicy(t, f)
	f.start()
	wantRecount(f, "after the start")
	for range 3 {
		historyWorkload(f, func(name string) { wantRecount(f, name) })
	}
	f.create(f.c.Storage.Root, "held") // its pin is given up by no one
	if err := f.service.Close(); err != nil {
		t.Fatal(err)
	}
	if err := reopen(f); err != nil {
		t.Fatal(err)
	}
	wantRecount(f, "after a restart")
}

// An orphan the policy keeps for now is owed a reclaim. It counts in the use
// and not as unreclaimable.
func TestHistoryUseCountsOwedReclaims(t *testing.T) {
	f := setup(t, "sim")
	f.c.ReportHistory = true
	policy := localPolicy(t, f)
	held := true
	policy.SetReferences(func(fsapi.ObjectID) bool { return held })
	f.c.Reclamation = policy
	f.start()
	orphanOf(f, "a")
	orphanOf(f, "b")
	if n := len(f.service.orphans); n != 2 {
		t.Fatalf("fixture: %d reclaims owed, want 2", n)
	}
	wantRecount(f, "two reclaims owed")
	if h := f.service.Status().History; h.UnreclaimableOrphans != 0 || h.UnreclaimableBytes != 0 {
		t.Fatalf("orphans that wait for a reference count as unreclaimable: %+v", h)
	}
	held = false
	f.ok(fsapi.Command{Operation: fsapi.Reap})
	if n := len(f.service.orphans); n != 0 {
		t.Fatalf("%d reclaims owed after the sweep", n)
	}
	wantRecount(f, "after the sweep")
}

// Reservation files that cannot be removed are the use of their limit.
func TestHistoryUseCountsKeptReservations(t *testing.T) {
	f := setup(t, "sim")
	f.c.ReportHistory = true
	f.c.Logf = func(string, ...any) {}
	f.c.Reservations = &failingRoot{Filesystem: f.c.Reservations, syncs: 1 << 30}
	f.start()
	for i := range 5 {
		f.create(f.c.Storage.Root, fmt.Sprint(i))
	}
	assertCode(t, createAny(f, fsapi.Create, "0"), fsapi.Exists)
	wantRecount(f, "with kept files")
	if l := limitOf(f, "reservations"); l.Use < 5 || l.Limit != 4096 || l.GrowthLimit != l.Limit {
		t.Fatalf("reservations: %+v", l)
	}
}

// With Trim on the history also shrinks, on another goroutine than the
// worker's and with no command after it. The report follows.
func TestHistoryUseFollowsATrim(t *testing.T) {
	f := setup(t, "sim")
	f.c.ReportHistory = true
	f.c.Storage.Reuse, f.c.Storage.Trim = true, true
	f.c.Storage.IntervalBytes = 1 << 10
	f.c.Segment.MaximumBytes = 4 << 10
	f.c.Reclamation = localPolicy(t, f)
	f.start()
	h := f.create(f.c.Storage.Root, "busy").Handle
	within := func(d time.Duration, cond func() bool) bool {
		for deadline := time.Now().Add(d); !cond(); time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				return false
			}
		}
		return true
	}
	// A trim counted after the reply of a write ran while the worker was idle,
	// so nothing but the trim itself can have updated the report. Three of
	// them: one may have shrunk the journal just before that reply. The wait is
	// for the trim itself: a loaded machine takes longer for one than any guess.
	idle, writes := 0, 0
	for ; idle < 3 && writes < 1000; writes++ {
		f.writeCommit(h, writes+1)
		trims := f.service.Trim().Trims
		f.service.applied.Store.WaitTrimmed() // the worker is idle
		if f.service.Trim().Trims == trims {
			continue
		}
		idle++
		if !within(10*time.Second, func() bool { return fmt.Sprint(historyOf(f)) == fmt.Sprint(recounted(f)) }) {
			t.Fatalf("after %d writes: reported %v, recounted %v, trim %+v", writes+1, historyOf(f), recounted(f), f.service.Trim())
		}
	}
	if idle < 3 {
		t.Fatalf("fixture: %d trims behind an idle worker in %d writes", idle, writes)
	}
}

// Whichever limit a volume runs into, the report names it first, and shows it
// four fifths full while creates still pass: the threshold of the warning.
// With Trim on this holds too if the volume fills. If trims make room in time
// (task ub5) it does not fill, and creates pass whatever the report says.
func TestHistoryUseWarnsBeforeGrowthStops(t *testing.T) {
	names := map[string]string{"operations": "operations", "frames": "frames", "replay-bytes": "bytes", "segment-bytes": "bytes", "segments": "segments", "reservations": "reservations"}
	for _, c := range removeCases() {
		name, ok := names[c.name]
		if !ok {
			continue // a budget of the catalog, not of the history
		}
		for _, trim := range []bool{false, true} {
			if trim && !c.history {
				continue // no trim gives reservation files back
			}
			t.Run(fmt.Sprintf("%s/trim-%v", c.name, trim), func(t *testing.T) {
				t.Parallel()
				warnsBeforeGrowthStops(t, c, name, trim)
			})
		}
	}
}

func warnsBeforeGrowthStops(t *testing.T, c removeCase, name string, trim bool) {
	f := &fixture{t: t, backend: "sim", counter: 20000}
	setupIn(t, f)
	f.c.ReportHistory = true
	f.c.Storage.Reuse, f.c.Storage.Trim = trim, trim
	f.c.Segment.MaximumBytes = 64 << 10
	f.c.Limits.Reservations = 400
	c.configure(&f.c)
	f.c.Reclamation = localPolicy(t, f)
	f.start()
	r := &removeRig{fixture: f, c: c}
	warned := 0
	for i := 0; ; i++ {
		if trim && i == trimmedFiles {
			t.Logf("trims made room for %d files, %d of them after the warning", i, warned)
			return
		}
		if i == 1000 {
			t.Fatal("the volume never filled")
		}
		l := limitOf(f, name)
		if l.Use > l.GrowthLimit || l.GrowthLimit >= l.Limit && name != "reservations" {
			t.Fatalf("%+v while growth passes", l)
		}
		if 5*l.Use > 4*l.GrowthLimit {
			warned++
		}
		if len(r.held) == heldFiles {
			r.forget(1)
		}
		if code := r.grow(fmt.Sprintf("f%04d", i)); code == fsapi.NoSpace {
			break
		} else if code != fsapi.OK {
			t.Fatal(code)
		}
	}
	h, l := f.service.Status().History, limitOf(f, name)
	t.Logf("%d files, %d of them after the warning, %+v", len(r.names), warned-1, l)
	if h.First != name || warned < 2 || 10*l.Use < 9*l.GrowthLimit {
		t.Fatalf("first limit %q, want %q; %d creates tried after the warning; %+v", h.First, name, warned, h)
	}
}

// An orphan with too many releases for one frame, and no room for a shortened
// reclaim, is counted with its bytes, also by the start's sweep after a
// restart. A later command does not change it, a start with room does.
func TestHistoryUseCountsUnreclaimableOrphans(t *testing.T) {
	f := setup(t, "sim")
	wornConfig(t, f, false)
	f.c.Segment.MaximumBytes = 8 << 10
	f.start()
	makeWorn(f, fsapi.Unlink)
	h, code := openFile(f, "worn")
	assertCode(t, fsapi.Result{Code: code}, fsapi.OK)
	f.ok(fsapi.Command{Operation: fsapi.Write, Handle: h, Data: make([]byte, 321)})
	f.ok(fsapi.Command{Operation: fsapi.Release, Handle: h})
	wearPins(f, "worn", 100)
	wantOrphans(f, "before the unlink", 0, 0)
	most := f.c.Apply.MaxBytes
	removeWornAtLimit(f)
	wantOrphans(f, "after the unlink", 1, 321)
	f.ok(fsapi.Command{Operation: fsapi.Reap})
	wantOrphans(f, "after a sweep without room", 1, 321)
	wantRecount(f, "with an unreclaimable orphan")
	s := f.service
	room := s.config.Apply.MaxBytes - s.writer.Usage().Bytes
	s.config.Apply.MaxBytes = most
	orphanOf(f, "other")
	wantOrphans(f, "after another file", 1, 321)
	f.c.Apply.MaxBytes = s.writer.Usage().Bytes + room
	again(f)
	wantOrphans(f, "after a restart without room", 1, 321)
	f.c.Apply.MaxBytes = most
	again(f)
	wantOrphans(f, "after a restart with room", 0, 0)
	wantRecount(f, "after the reclaim")
}

// wantOrphans checks the reported unreclaimable orphans and their bytes.
func wantOrphans(f *fixture, when string, orphans int, bytes int64) {
	f.t.Helper()
	if h := f.service.Status().History; h.UnreclaimableOrphans != orphans || h.UnreclaimableBytes != bytes {
		f.t.Fatalf("%s: %d unreclaimable orphans with %d bytes, want %d with %d", when, h.UnreclaimableOrphans, h.UnreclaimableBytes, orphans, bytes)
	}
}

// Once there is room a sweep reclaims the orphan, and it is reported no more
// by the same service: the alert on it ends (review ec5-1 N4).
func TestHistoryUseForgetsAReclaimedOrphan(t *testing.T) {
	for _, trim := range []bool{false, true} {
		t.Run(fmt.Sprintf("trim-%v", trim), func(t *testing.T) {
			f := setup(t, "os")
			smallWorn(t, f, trim)
			f.start()
			f.service.trim.mu.Lock()
			f.service.trim.ready = false // every release stays
			f.service.trim.mu.Unlock()
			makeWorn(f, fsapi.Unlink)
			wearPins(f, "worn", smallPins)
			most := f.service.config.Apply.MaxBytes
			removeWornAtLimit(f)
			wantOrphans(f, "after the unlink", 1, 0)
			f.service.config.Apply.MaxBytes = most
			f.ok(fsapi.Command{Operation: fsapi.Reap})
			if n := orphanCount(f); n != 0 {
				t.Fatalf("%d orphans after a sweep with room", n)
			}
			wantOrphans(f, "after the reclaim", 0, 0)
		})
	}
}

// Commands that journal nothing can still change the report: a sweep that
// finds an orphan it cannot reclaim, and a refused create whose reservation
// file cannot be removed.
func TestHistoryUseChangesWithoutAFrame(t *testing.T) {
	f := setup(t, "sim")
	wornConfig(t, f, false)
	f.c.Segment.MaximumBytes = 8 << 10
	f.c.Logf = func(string, ...any) {}
	f.c.Storage.Limits.Objects = 3
	files := &failingUnlink{Filesystem: f.c.Reservations}
	f.c.Reservations = files
	policy := localPolicy(t, f)
	held := true
	policy.SetReferences(func(fsapi.ObjectID) bool { return held })
	f.c.Reclamation = policy
	f.start()
	makeWorn(f, fsapi.Unlink)
	wearPins(f, "worn", 100)
	f.ok(fsapi.Command{Operation: fsapi.Unlink, Parent: f.c.Storage.Root, Name: "worn"})
	f.create(f.c.Storage.Root, "last")
	wantOrphans(f, "while a reference holds it", 0, 0)
	tip := f.service.observedSource.Sequence
	held = false
	most := f.service.config.Apply.MaxBytes
	f.service.config.Apply.MaxBytes = f.service.writer.Usage().Bytes // no room for the reclaim
	f.ok(fsapi.Command{Operation: fsapi.Reap})
	f.service.config.Apply.MaxBytes = most
	wantOrphans(f, "after the sweep", 1, 0)
	files.fail = true
	assertCode(t, createAny(f, fsapi.Create, "refused"), fsapi.NoSpace)
	wantRecount(f, "after the refused create")
	if l := limitOf(f, "reservations"); l.Use != 1 {
		t.Fatalf("%d reservations reported, want 1", l.Use)
	}
	if now := f.service.observedSource.Sequence; now != tip {
		t.Fatalf("fixture: the journal went from %d to %d", tip, now)
	}
}

// A controlled command is reported without a native one after it.
func TestHistoryUseAfterAControlledCommand(t *testing.T) {
	f := setup(t, "os")
	permissions, err := NewUnixPermissions(uid(60))
	if err != nil {
		t.Fatal(err)
	}
	f.c.Permissions, f.c.ReportHistory = permissions, true
	f.start()
	before := limitOf(f, "frames").Use
	c := fsapi.Command{Mount: f.c.Storage.Volume, Generation: f.c.Workspace.ID, Operation: fsapi.Mkdir, Parent: f.c.Storage.Root, Name: "controlled", Mode: 0o770}
	err = f.service.Controlled(t.Context(), *f.c.Validation, func(ctx context.Context, cut *ControlledCut) error {
		plan, err := cut.PlanControlled(ctx, fsapi.Cred{UID: 1000, GID: 1001, Groups: []uint32{200}}, c, uid(61), fsapi.ObjectID{Home: f.c.Storage.Volume, Allocation: uid(62)}, nil)
		if err == nil {
			_, err = cut.ApplyControlled(ctx, plan, false)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); limitOf(f, "frames").Use == before; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the frames of a controlled command are not reported")
		}
	}
}

// Default path: without ReportHistory nothing is kept or reported. With it
// the same commands write the same journal bytes and do the same counted
// work, and a publication allocates nothing.
func TestHistoryReportAddsNoWork(t *testing.T) {
	run := func(report bool) (*fixture, workstats.Snapshot) {
		f := setup(t, "sim")
		f.c.ReportHistory = report
		f.c.Random = &sequence{}
		f.c.Reclamation = localPolicy(t, f)
		f.start()
		before := workstats.Read()
		historyWorkload(f, func(string) {})
		return f, workstats.Read().Sub(before)
	}
	off, offWork := run(false)
	on, onWork := run(true)
	if off.service.history != nil || off.service.Status().History != nil {
		t.Fatal("a history report without the switch")
	}
	if offWork != onWork {
		t.Fatalf("work without the report %+v, with it %+v", offWork, onWork)
	}
	if a, b := off.service.selection.Through, on.service.selection.Through; a != b {
		t.Fatalf("the journals differ: %+v and %+v", a, b)
	}
	s := on.service
	if n := testing.AllocsPerRun(100, func() {
		s.history.published = historyMark{} // as after a journaled command
		s.publishHistory()
	}); n != 0 {
		t.Fatalf("a publication allocates %v times", n)
	}
}

// sequence is a reader whose bytes only depend on how many were read.
type sequence struct{ n uint64 }

func (s *sequence) Read(p []byte) (int, error) {
	for i := range p {
		s.n = s.n*6364136223846793005 + 1442695040888963407
		p[i] = byte(s.n >> 56)
	}
	return len(p), nil
}
