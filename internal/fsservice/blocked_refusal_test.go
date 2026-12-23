package fsservice

import (
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Tasks 0c5, vb5 and 2c5 together: what a refusal gives back must not make a
// clean stop doubt the journal's end, and a journal fault inside a create or
// an unlink must keep the S6b guard and what the next start needs.

// reclaiming restarts the stop fixture with the local reclamation policy.
func (x *stopFixture) reclaiming() {
	x.t.Helper()
	x.stop(false)
	x.c.Reclamation = localPolicy(x.t, x.fixture)
	x.c.Logf = func(string, ...any) {}
	x.check()
}

// TestRefusalsLeaveACleanEnd: refused creates, whose reservation files are
// removed or cannot be, leave the service healthy and the journal ending at
// the last selected frame, so the stop drops the guard.
func TestRefusalsLeaveACleanEnd(t *testing.T) {
	for _, kept := range []int{0, 3} {
		t.Run(fmt.Sprintf("kept-%d", kept), func(t *testing.T) {
			t.Parallel()
			x := newStopFixture(t, 121)
			x.reclaiming()
			s := x.service
			if kept > 0 {
				s.config.Reservations = &failingRoot{Filesystem: s.config.Reservations, syncs: 1 << 30}
			}
			objects := s.config.Storage.Limits.Objects
			s.config.Storage.Limits.Objects = 1
			for _, op := range []fsapi.Operation{fsapi.Create, fsapi.Mkdir, fsapi.SymlinkOp} {
				assertCode(t, createAny(x.fixture, op, "never"), fsapi.NoSpace)
			}
			s.config.Storage.Limits.Objects = objects
			wantFiles(t, x.fixture, "refused", kept)
			if s.State() != Serving {
				t.Fatalf("state %v after refusals", s.State())
			}
			x.stop(false)
			x.check()
			wantFiles(t, x.fixture, "after the start", 0)
			x.after()
		})
	}
}

// TestSkippedReclaimLeavesACleanEnd: an unlink whose reclaim one frame cannot
// hold (2c5 review B1), with no room left for a shortened one either (task
// ac5), journals the unlink only; the writer still vouches for the end a clean
// stop names. A start with the normal limit reclaims the object.
func TestSkippedReclaimLeavesACleanEnd(t *testing.T) {
	f := setup(t, "sim")
	smallWorn(t, f, false)
	f.start()
	a := f.create(f.c.Storage.Root, "worn")
	f.ok(fsapi.Command{Operation: fsapi.Release, Handle: a.Handle})
	f.ok(fsapi.Command{Operation: fsapi.Forget, Object: a.Attr.Object, Count: 1})
	wearPins(f, "worn", smallPins)
	removeWornAtLimit(f)
	if n := orphanCount(f); n != 1 {
		t.Fatalf("fixture: %d orphans, want the one whose reclaim has no room", n)
	}
	last, ok := f.service.writer.End()
	if end := f.service.cleanEnd(); !ok || end == 0 || end != last {
		t.Fatalf("clean end %d, the writer's %d (%v)", end, last, ok)
	}
	f.stop()
	resume(f)
	if n := orphanCount(f); n != 0 {
		t.Fatalf("%d orphans after a start with room", n)
	}
}

// TestBlockedNamespaceStopKeepsGuard: a journal step fails inside a create
// or an unlink, then a normal Close. The guard stays, a create's
// reservation file stays until the next start, and that start serves with
// the command whole or absent.
func TestBlockedNamespaceStopKeepsGuard(t *testing.T) {
	for _, op := range []fsapi.Operation{fsapi.Create, fsapi.Unlink} {
		for _, fault := range []struct {
			point string
			nth   int
		}{{"before-append", 1}, {"after-append", 1}, {"after-append", 2}, {"before-sync", 1}, {"after-sync", 1}} {
			t.Run(fmt.Sprintf("op%d/%s-%d", op, fault.point, fault.nth), func(t *testing.T) {
				t.Parallel()
				for _, warm := range stopWarm {
					x := newStopFixture(t, warm)
					x.reclaiming()
					root := x.c.Storage.Root
					remove := fsapi.Command{Operation: fsapi.Unlink, Parent: root, Name: "b"}
					if op == fsapi.Unlink {
						b := x.create(root, "b")
						x.ok(fsapi.Command{Operation: fsapi.Release, Handle: b.Handle})
						x.ok(fsapi.Command{Operation: fsapi.Forget, Object: b.Attr.Object, Count: 1})
					}
					x.fail = at(fault.point, fault.nth)
					var code fsapi.Errno
					files := 0
					if op == fsapi.Create {
						code, files = createAny(x.fixture, op, "b").Code, 1
					} else {
						code = x.request(remove).Code
					}
					if code == fsapi.OK || x.service.State() != Blocked {
						t.Fatalf("fixture: %v, state %v", code, x.service.State())
					}
					x.fail = nil
					x.stop(true)
					wantFiles(t, x.fixture, "blocked", files)
					x.check()
					wantFiles(t, x.fixture, "after the start", 0)
					// Whole or absent: whichever it is, "b" can be made and
					// removed.
					switch code := x.request(remove).Code; code {
					case fsapi.OK, fsapi.NotFound:
					default:
						t.Fatalf("unlink after the start: %v", code)
					}
					b := x.create(root, "b")
					x.ok(fsapi.Command{Operation: fsapi.Release, Handle: b.Handle})
					x.ok(fsapi.Command{Operation: fsapi.Forget, Object: b.Attr.Object, Count: 1})
					x.ok(remove)
					if n := orphanCount(x.fixture); n != 0 {
						t.Fatalf("%d orphans left", n)
					}
					x.after()
				}
			})
		}
	}
}
