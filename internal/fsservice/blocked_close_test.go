package fsservice

import (
	"context"
	"encoding/binary"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/index"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Task 0c5: a service that is blocked, or whose journal does not end at the
// last selected frame, keeps the S6b guard at Close. The next start then
// takes the crash path instead of refusing with U1 for ever.

// stopFixture is a Trim volume with one open file that is written in
// blocks of stopWrite bytes, one after the other.
type stopFixture struct {
	*fixture
	h fsapi.OpenHandle
	// want is what was acknowledged. After a failed write, tail is what that
	// write would have appended to it.
	want, tail []byte
	// fail is the journal failpoint (nil: none).
	fail func(string) error
}

const stopWrite = 3

func newStopFixture(t *testing.T, writes int) *stopFixture {
	t.Helper()
	x := &stopFixture{fixture: setup(t, "os")}
	x.c.Storage.Reuse, x.c.Storage.Trim = true, true
	x.c.Storage.IntervalBytes = 1 << 10
	x.c.Segment.MaximumBytes = 4 << 10
	x.c.Segment.Failpoint = func(p string) error {
		if x.fail == nil {
			return nil
		}
		return x.fail(p)
	}
	x.start()
	x.h = x.create(x.c.Storage.Root, "a").Handle
	for range writes {
		if code := x.write(); code != fsapi.OK {
			t.Fatalf("write: %v", code)
		}
	}
	if storage.MarkSequence(x.service.Trim().Anchor) == 0 {
		t.Fatal("fixture: no trim, so no floor")
	}
	return x
}

// write appends the next block to the file.
func (x *stopFixture) write() fsapi.Errno {
	x.t.Helper()
	n := byte(len(x.want)/stopWrite%250 + 1)
	x.tail = []byte{n, n, n}
	r := x.request(fsapi.Command{Operation: fsapi.Write, Handle: x.h, Offset: int64(len(x.want)), Data: x.tail})
	if r.Code == fsapi.OK {
		x.want, x.tail = append(x.want, x.tail...), nil
	}
	return r.Code
}

// block writes until a write fails and the service blocks.
func (x *stopFixture) block() {
	x.t.Helper()
	for range 60 {
		if x.write() != fsapi.OK {
			if x.service.State() != Blocked {
				x.t.Fatal("fixture: a write failed and the service serves on")
			}
			x.fail = nil
			return
		}
	}
	x.t.Fatal("fixture: the fault was never reached")
}

// guard reads the guard and the floor of the closed store's record.
func (x *stopFixture) guard() (on bool) {
	x.t.Helper()
	host := x.c.Workspace.Data.(interface{ HostPath() string }).HostPath()
	ix, err := index.OpenBolt(filepath.Join(host, "index.db"), index.BoltOptions{Layout: index.V2, Existing: true})
	if err != nil {
		x.t.Fatal(err)
	}
	defer func() { _ = ix.Close() }()
	err = ix.View(func(r index.Reader) error {
		raw, _, err := r.Get(index.Meta, index.StateKey)
		if err != nil {
			return err
		}
		rec, err := index.DecodeCheckpoint(raw)
		if err != nil {
			return err
		}
		if storage.MarkSequence(rec.Floor) == 0 {
			x.t.Fatal("fixture: the kept record names no floor")
		}
		bucket, open, err := r.Get(index.S6bOpen, []byte("epoch"))
		if err != nil {
			return err
		}
		meta, key, err := r.Get(index.Meta, index.S6bEpochKey)
		if err != nil {
			return err
		}
		if open != key || open && (binary.BigEndian.Uint64(bucket) != rec.Epoch || binary.BigEndian.Uint64(meta) != rec.Epoch) {
			x.t.Fatalf("half a guard: bucket %x, key %x, record %d", bucket, meta, rec.Epoch)
		}
		on = open
		return nil
	})
	if err != nil {
		x.t.Fatal(err)
	}
	return on
}

// stop closes the service and requires the guard to be on or off.
func (x *stopFixture) stop(guard bool) {
	x.t.Helper()
	if err := x.service.Close(); err != nil {
		x.t.Fatalf("close: %v", err)
	}
	if on := x.guard(); on != guard {
		x.t.Errorf("guard after the stop: %v, want %v", on, guard)
	}
	// A second Close changes nothing.
	if err := x.service.Close(); err != nil {
		x.t.Fatalf("second close: %v", err)
	}
	if on := x.guard(); on != guard {
		x.t.Errorf("guard after the second close: %v, want %v", on, guard)
	}
	x.service = nil
}

// restart starts the kept volume with a new generation.
func (x *stopFixture) restart() error {
	x.t.Helper()
	x.counter++
	x.c.Workspace.ID = uid(x.counter)
	s, err := New(x.t.Context(), x.c)
	if err != nil {
		return err
	}
	x.service = s
	return nil
}

// check starts the volume and reads the file: every acknowledged block, and
// the failed write whole or not at all. It reports whether that was there.
func (x *stopFixture) check() (applied bool) {
	x.t.Helper()
	if err := x.restart(); err != nil {
		x.t.Fatalf("start refused: %v", err)
	}
	if r := x.service.Reuse(); !r.Reused {
		x.t.Fatalf("store not reused: %+v", r)
	}
	l := x.ok(fsapi.Command{Operation: fsapi.Lookup, Parent: x.c.Storage.Root, Name: "a"})
	x.h = x.ok(fsapi.Command{Operation: fsapi.Open, Object: l.Attr.Object, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite}}).Handle
	got := x.ok(fsapi.Command{Operation: fsapi.Read, Handle: x.h, Size: 1 << 16}).Data
	switch string(got) {
	case string(x.want):
	case string(x.want) + string(x.tail):
		applied = true
		x.want = got
	default:
		x.t.Fatalf("%d bytes after the restart, want %d acknowledged and the failed write whole or absent", len(got), len(x.want))
	}
	x.tail = nil
	return applied
}

// after proves the volume is healthy again: it takes a write, stops
// cleanly without the guard, and starts once more.
func (x *stopFixture) after() {
	x.t.Helper()
	if code := x.write(); code != fsapi.OK {
		x.t.Fatalf("write after the restart: %v", code)
	}
	x.stop(false)
	x.check()
	x.stop(false)
}

// at fails the nth hit of a journal failpoint.
func at(point string, nth int) func(string) error {
	return func(p string) error {
		if p == point {
			if nth--; nth == 0 {
				return errInjected
			}
		}
		return nil
	}
}

// stopWarm are write counts whose stops fall on different sides of an
// index commit, so that the suffix after the kept record is empty for some
// and not for others.
var stopWarm = []int{100, 121, 143, 160, 177}

// TestBlockedCloseKeepsGuard: every way a journal write can fail, then a
// normal Close. Before the fix several of these volumes never started again
// ("U1: floored epoch N has a suffix of 1 frames ...").
func TestBlockedCloseKeepsGuard(t *testing.T) {
	type fault struct {
		name    string
		arm     func(*stopFixture)
		applied string // the failed write after the start: "yes", "no", or "some" (no when the fault hits a rotation)
	}
	journal := func(point string, nth int, applied string) fault {
		return fault{point + map[int]string{1: "", 2: "-second"}[nth], func(x *stopFixture) { x.fail = at(point, nth) }, applied}
	}
	stage := func(name string) fault {
		return fault{"tail-" + name, func(x *stopFixture) {
			x.service.tail.stage = func(s string) error {
				if s == name {
					return errInjected
				}
				return nil
			}
		}, "yes"}
	}
	faults := []fault{
		journal("before-append", 1, "no"),         // no frame
		journal("after-append", 1, "no"),          // the MUTATION only
		journal("before-append", 2, "no"),         // the MUTATION only
		journal("after-append", 2, "some"),        // both, the COMMIT not synced
		journal("before-sync", 1, "some"),         // both, not synced
		journal("after-sync", 1, "some"),          // both, synced
		journal("before-create", 1, "no"),         // the SEAL is the end
		journal("after-create", 1, "no"),          // an empty next segment
		journal("before-rename", 1, "no"),         // the SEAL under the open name
		journal("after-rename", 1, "no"),          // the SEAL under the closed name
		journal("before-directory-sync", 2, "no"), // the next OPEN is the end
		stage("appended"), stage("synced"), stage("read-back"), stage("advanced"),
	}
	for _, f := range faults {
		t.Run(f.name, func(t *testing.T) {
			t.Parallel()
			seen := 0
			for _, warm := range stopWarm {
				x := newStopFixture(t, warm)
				f.arm(x)
				x.block()
				x.stop(true)
				applied := x.check()
				if f.applied == "yes" && !applied || f.applied == "no" && applied {
					t.Errorf("after %d writes: failed write applied %v, want %q", warm, applied, f.applied)
				}
				if applied {
					seen++
				}
				x.after()
			}
			if f.applied == "some" && seen == 0 {
				t.Error("fixture: the fault never hit a write's own frames")
			}
		})
	}
}

// TestBlockedCloseWithoutSuffixKeepsGuard: the journal ends at the last
// selected frame, but the service was blocked. It keeps the guard: a
// service that stopped serving for a fault does not vouch for its journal.
func TestBlockedCloseWithoutSuffixKeepsGuard(t *testing.T) {
	for name, block := range map[string]func(*Service){
		"external":     func(s *Service) { s.BlockAdmission("test") },
		"prefix-check": func(s *Service) { s.prefixFailed(errInjected) },
		"pass":         func(s *Service) { s.passFailed("index record") },
		"state":        func(s *Service) { s.setState(Blocked, "completion-failed") },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			x := newStopFixture(t, 121)
			block(x.service)
			x.stop(true)
			x.check()
			x.after()
		})
	}
}

// TestPassFailingInCloseKeepsGuard (review N2): the background pass finds
// its mismatch while Close waits for it in stopPass, so the worker had ended
// unblocked and only stopReason tells. The pass is a stand-in that fails
// once it is canceled: a real one also blocks the store, which then writes
// no final record and would hide a missing check.
func TestPassFailingInCloseKeepsGuard(t *testing.T) {
	x := newStopFixture(t, 121)
	s := x.service
	s.stopPass()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	s.pass = backgroundPass{cancel: cancel, done: done}
	go func() {
		defer close(done)
		<-ctx.Done()
		s.passFailed("index record")
	}()
	x.stop(true)
	if s.endedBlocked {
		t.Fatal("fixture: the service was blocked before the worker ended")
	}
	x.check()
	x.after()
}

// TestCloseWithUnselectedTailKeepsGuard: the service is healthy, but the
// journal it was started on ends in a frame that is not selected (a SEAL or
// a MUTATION without its COMMIT), and it wrote none itself. It cannot name
// the end of the file, so the guard stays until a stop that can.
func TestCloseWithUnselectedTailKeepsGuard(t *testing.T) {
	for name, fail := range map[string]func(string) error{
		"seal":     at("before-create", 1),
		"mutation": at("after-append", 1),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			x := newStopFixture(t, 121)
			x.fail = fail
			x.block()
			x.stop(true)
			for range 2 {
				if err := x.restart(); err != nil {
					t.Fatalf("start refused: %v", err)
				}
				x.stop(true)
			}
			x.check()
			x.after()
		})
	}
}

// tornSource cuts one journal write short.
type tornSource struct {
	storage.Filesystem
	armed bool
}

func (s *tornSource) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	f, err := s.Filesystem.Open(ctx, name, flag, perm)
	if err != nil || !strings.HasSuffix(name, ".hfj") {
		return f, err
	}
	return &tornFile{File: f, s: s}, nil
}

type tornFile struct {
	vfs.File
	s *tornSource
}

func (f *tornFile) WriteAt(ctx context.Context, p []byte, off int64) (int, error) {
	if !f.s.armed {
		return f.File.WriteAt(ctx, p, off)
	}
	f.s.armed = false
	n, err := f.File.WriteAt(ctx, p[:len(p)/2], off)
	return n, errors.Join(err, errInjected)
}

// TestBlockedCloseTornFrame records what the guard does not change: half a
// frame at the end of the journal refuses every start, with Trim or
// without, because the service never repairs a torn tail (New). The refusal
// names the torn tail, not U1, and the guard is kept.
func TestBlockedCloseTornFrame(t *testing.T) {
	for _, trim := range []bool{false, true} {
		x := &stopFixture{fixture: setup(t, "os")}
		src := &tornSource{Filesystem: x.c.Source}
		x.c.Source = src
		x.c.Storage.Reuse, x.c.Storage.Trim = trim, trim
		x.c.Storage.IntervalBytes = 1 << 10
		x.c.Segment.MaximumBytes = 4 << 10
		x.start()
		x.h = x.create(x.c.Storage.Root, "a").Handle
		for range 121 {
			if code := x.write(); code != fsapi.OK {
				t.Fatalf("write: %v", code)
			}
		}
		src.armed = true
		x.block()
		if trim {
			x.stop(true)
		} else {
			if err := x.service.Close(); err != nil {
				t.Fatal(err)
			}
			x.service = nil
			x.workspace()
		}
		var torn *segment.TornTail
		if err := x.restart(); !errors.As(err, &torn) {
			t.Fatalf("trim %v: start over a torn frame: %v", trim, err)
		}
	}
}
