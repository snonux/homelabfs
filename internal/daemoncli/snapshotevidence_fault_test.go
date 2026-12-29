package daemoncli

// Faults of the barrier with the real checkpoint producer (task 9b5): what
// TestSnapshotEvidenceEndToEnd does undisturbed. Common to all: a set that is
// not RELEASED(CAPTURED) is never reported as captured, restore.Validate
// refuses what was collected of it, and no journal or checkpoint file is lost.

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/snapshot/barrier"
)

// short deadlines for a barrier that is to fail.
func (e *evidenceCluster) short(cut, hold uint32) {
	e.deadlines = admin.SnapshotDeadlines{GateMS: 30000, CutMS: cut, HoldMS: hold}
}

// request has A accept the barrier.
func (s *evidenceSet) request() {
	t := s.e.t
	t.Helper()
	if _, err := retried(t, func() (admin.SnapshotReply, error) { return s.e.request(0, s.id, s.e.auth) }); err != nil {
		t.Fatal(err)
	}
}

// unusable fails unless the set, as sequencer a and the records of daemon a
// have it, is refused because it was never released. Every dataset is
// snapshotted first, as a tool would that ignores the barrier. No checkpoint of
// this set may be on its way to A's disk: the refusal would be the copy's.
func (s *evidenceSet) unusable(a int) {
	t := s.e.t
	t.Helper()
	if r, err := s.e.status(a, s.id); err == nil && r.Status.Outcome != nil && *r.Status.Outcome == "CAPTURED" {
		t.Fatalf("reported as captured: %+v", r.Status)
	}
	if p := slices.Concat(s.e.bookPhases(0, s.id), s.e.bookPhases(1, s.id)); slices.Contains(p, "RELEASED") {
		t.Fatalf("records %v", p)
	}
	for _, x := range s.e.allow.Entries {
		if s.entries[x.Dataset] == nil {
			s.take(x)
		}
	}
	want := "want CUT and RELEASED"
	if s.records(a).cutRef == (record.NormalRef{}) {
		want = "restore: refused (seal)" // without a CUT there is nothing to seal
	}
	if _, out, err := s.restored(a); err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("an incomplete set: %+v, %v, want %q", out, err, want)
	}
}

// aborted waits for the end of the set at daemon a.
func (s *evidenceSet) aborted(a int, reason string) {
	t := s.e.t
	t.Helper()
	var last admin.SnapshotReply
	s.e.await("the end of the set", func() bool {
		last, _ = s.e.status(a, s.id)
		return last.Status != nil && last.Status.Outcome != nil
	})
	if last.Status.Phase != "ABORTED" || *last.Status.AbortReason != reason {
		t.Fatalf("%+v, not ABORTED(%s)", last.Status, reason)
	}
}

// kill stops daemon m, whose next start finds its disk as it is now: nothing
// that the stop still writes or closes is on it. During that let runs.
func (e *evidenceCluster) kill(m int, let func()) {
	e.t.Helper()
	copyTree(e.t, e.configs[m].ControlDir, e.configs[m].ControlDir+".killed", false)
	e.cancels[m]()
	let()
	e.stopOne(m)
}

// again restarts the three daemons under a new pair, each on a copy of its disk:
// an A that published stays locked in this process (normalnode.Node.Close).
func (e *evidenceCluster) again(a, b int) {
	t := e.t
	t.Helper()
	e.stop()
	for _, c := range e.configs {
		image := c.ControlDir + ".killed"
		if _, err := os.Stat(image); errors.Is(err, fs.ErrNotExist) {
			copyTree(t, c.ControlDir, image, false)
		}
		if err := errors.Join(os.Rename(c.ControlDir, c.ControlDir+".old"), os.Rename(image, c.ControlDir)); err != nil {
			t.Fatal(err)
		}
	}
	e.restarted(a, b, nil)
	e.mu.Lock()
	defer e.mu.Unlock()
	e.halt = nil
	clear(e.copies) // their disk is closed
}

// Each of A, B and the third node stops at each step. The third node is not
// part of a barrier over data that A already has: the set completes and
// restores. Without A or B it does not, and the next pair ends it; a set that
// was released before stays so.
func TestSnapshotEvidenceStops(t *testing.T) {
	const held, half, released = "HELD", "half of the acks", "RELEASED"
	for _, point := range []string{pointStreams, pointPromise, pointPointer, pointPublished, held, half, released} {
		for victim, name := range []string{"A", "B", "C"} {
			t.Run(point+"/"+name, func(t *testing.T) {
				e := newEvidenceCluster(t, 0)
				e.write()
				s, before := e.set(0x51), e.journals()
				acked := 0
				switch point {
				case held, half:
					e.hold(s.id, e.auth)
					if point == half {
						acked = 4
					}
					for _, x := range e.allow.Entries[:acked] {
						if err := s.ack(x); err != nil {
							t.Fatal(err)
						}
					}
					e.kill(victim, func() {})
				case released:
					s.captured()
					acked = len(e.allow.Entries)
					e.kill(victim, func() {})
				default:
					halt := e.stopAt(point)
					s.request()
					e.wait(halt)
					halt.dead.Store(victim == 0)
					e.kill(victim, func() {
						if victim == 0 {
							e.goOn(halt)
						}
					})
					if victim != 0 {
						e.goOn(halt)
					}
				}
				if victim == 2 && point != released {
					e.awaitPhase(s.id, "HELD")
					for _, x := range e.allow.Entries[acked:] {
						if err := s.ack(x); err != nil {
							t.Fatal(err)
						}
					}
					if st := e.awaitPhase(s.id, "RELEASED"); *st.Outcome != "CAPTURED" {
						t.Fatalf("%+v", st)
					}
				}
				if victim == 1 && point != released {
					// A captures without B, and then moves its pointer and
					// writes CUT while unusable would copy its disk.
					e.await("A's CUT", func() bool { return s.records(0).cutRef != record.NormalRef{} })
					time.Sleep(50 * time.Millisecond) // a few turns of the driver
					s.unusable(0)
				}
				e.kept(before)
				e.again(0, 1)
				if victim != 2 && point != released {
					s.aborted(0, "restart")
					s.unusable(0)
					e.kept(before)
					return
				}
				if r, err := e.status(0, s.id); err != nil || r.Status.Phase != "RELEASED" || *r.Status.Outcome != "CAPTURED" || !r.Status.Pinned {
					t.Fatalf("after the restart: %+v %v", r.Status, err)
				}
				target, _, err := s.restored(0)
				if err != nil {
					t.Fatal(err)
				}
				s.compare(target, map[string]string{"from-b": "written by B"}, 3000)
				e.kept(before)
			})
		}
	}
}

// B answers late, after A stopped waiting, and every first answer to an ask is
// lost. The set completes with one end.
func TestSnapshotEvidenceSlowB(t *testing.T) {
	e := newEvidenceCluster(t, 0)
	e.write()
	var asks atomic.Int64
	var slept atomic.Bool
	e.answers(1, func(a record.SnapshotAsk) (bool, bool) {
		if a.Op == record.SnapshotDecide && !slept.Swap(true) {
			time.Sleep(5500 * time.Millisecond) // more than snapshotAskTimeout
		}
		return false, asks.Add(1)%2 == 1
	})
	s := e.set(0x51)
	s.captured()
	if !slept.Load() {
		t.Fatal("B was never slow")
	}
	ends := func(m int) int {
		return len(slices.DeleteFunc(e.bookPhases(m, s.id), func(p string) bool { return p != "RELEASED" && p != "ABORTED" }))
	}
	if ends(0) != 1 || ends(1) > 1 { // B may hold its decision alone
		t.Fatalf("%v, %v", e.bookPhases(0, s.id), e.bookPhases(1, s.id))
	}
	target, _, err := s.restored(0)
	if err != nil {
		t.Fatal(err)
	}
	s.compare(target, map[string]string{"from-b": "written by B"}, 3000)
	e.again(1, 2) // knows the set from B alone
	if r, err := e.status(1, s.id); err != nil || r.Status.Phase != "RELEASED" || *r.Status.Outcome != "CAPTURED" || ends(1) != 1 {
		t.Fatalf("B as the next sequencer: %+v %v, %v", r.Status, err, e.bookPhases(1, s.id))
	}
}

// Without its evidence A captures nothing: no publication, no copy of the other
// streams, or a copy that ends before what K covers. The barrier ends at its
// cut deadline; with no publication A refuses it at once and begins none. With the
// evidence the next one completes.
func TestSnapshotEvidenceMissing(t *testing.T) {
	names := map[string]string{"from-b": "written by B"}
	for name, prepare := range map[string]func(*evidenceCluster){
		"nothing published": func(*evidenceCluster) {},
		"no copies":         func(e *evidenceCluster) { e.mutate() },
		"a frame short":     func(e *evidenceCluster) { e.mutate(); e.deliver(0, 1) },
	} {
		t.Run(name, func(t *testing.T) {
			e := newEvidenceCluster(t, 0)
			prepare(e)
			before := e.journals()
			e.short(500, 120000)
			s := e.set(0x51)
			if name == "nothing published" {
				r, err := e.request(0, s.id, e.auth)
				if err == nil || r.Refusal != barrier.RefuseConflict || !strings.Contains(err.Error(), "nothing is published") {
					t.Fatalf("%+v: %v", r, err)
				}
				if p := slices.Concat(e.bookPhases(0, s.id), e.bookPhases(1, s.id)); len(p) != 0 {
					t.Fatalf("a refused request left records: %v", p)
				}
			} else {
				s.request()
				s.aborted(0, "cut-timeout")
			}
			s.unusable(0)
			disk := t.TempDir()
			copyTree(t, filepath.Join(e.configs[0].ControlDir, "normal-journal"), disk, false)
			store, err := closurestore.Open(t.Context(), openRoot(t, disk), e.auth.Cluster, e.auth.Closure)
			if err != nil {
				t.Fatal(err)
			}
			if c, ok, err := store.Current(); ok || err != nil {
				t.Fatalf("a checkpoint was published: %+v %v", c, err)
			}
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
			e.kept(before)

			e.short(30000, 120000)
			e.awaitAdmission(0)
			if name == "nothing published" {
				e.mutate()
			}
			e.deliver(0, 0)
			next := e.set(0x52)
			next.captured()
			target, _, err := next.restored(0)
			if err != nil {
				t.Fatal(err)
			}
			next.compare(target, names, 3000)
			s.unusable(0)
		})
	}
}

// One dataset is never acknowledged: the hold ends, and its late ack changes
// nothing.
func TestSnapshotEvidenceMissingAck(t *testing.T) {
	e := newEvidenceCluster(t, 0)
	e.write()
	e.short(30000, 1500)
	s := e.set(0x51)
	e.hold(s.id, e.auth)
	last := len(e.allow.Entries) - 1
	for _, x := range e.allow.Entries[:last] {
		if err := s.ack(x); err != nil {
			t.Fatal(err)
		}
	}
	s.aborted(0, "hold-timeout")
	if err := s.ack(e.allow.Entries[last]); err == nil || !strings.Contains(err.Error(), barrier.RefuseAborted) {
		t.Fatalf("a late ack: %v", err)
	}
	s.unusable(0)
}

// The authority changes while the capture runs, or under HELD: the set ends and
// is not used. The identical authority keeps A's view, so the next barrier
// completes.
func TestSnapshotEvidenceReinstall(t *testing.T) {
	for _, point := range []string{pointStreams, pointPromise, pointPointer, pointPublished, "HELD"} {
		t.Run(point, func(t *testing.T) {
			e := newEvidenceCluster(t, 0)
			e.write()
			s, before := e.set(0x51), e.journals()
			halt := e.stopAt(point) // "HELD" is none
			if point == "HELD" {
				e.hold(s.id, e.auth)
			} else {
				s.request()
				e.wait(halt)
			}
			done := make(chan error, 1)
			go func() {
				done <- errors.Join(e.serves[1].node.Replication().Install(e.auth), e.serves[0].node.Replication().Install(e.auth))
			}()
			e.await("the install", func() bool {
				o, _ := e.serves[0].node.CheckpointObservation()
				return o.ChangesWaiting > 0 || len(done) == 1
			})
			e.goOn(halt)
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			s.aborted(0, "transition")
			s.unusable(0)
			e.awaitAdmission(0)
			e.set(0x52).captured()
			s.unusable(0)
			e.kept(before)
		})
	}
}

// Another authority in the same process: A still holds the view it published
// from and refuses the install, so nobody ends the set until the restart. The
// new pair has another authority than A's checkpoint, which no barrier
// continues today; the old set stays unusable, the new one is never captured.
func TestSnapshotEvidenceNewAuthority(t *testing.T) {
	e := newEvidenceCluster(t, 0)
	e.write()
	s, before := e.set(0x51), e.journals()
	e.hold(s.id, e.auth)
	next := e.auth
	next.ManifestVersion++
	if err := e.serves[0].node.Replication().Install(next); !errors.Is(err, fsapi.Busy) {
		t.Fatalf("install: %v", err)
	}
	s.unusable(0)
	e.again(0, 1)
	s.aborted(0, "restart")
	s.unusable(0)
	e.awaitAdmission(0)
	e.write()
	e.short(500, 120000)
	second := e.set(0x52)
	second.request()
	second.aborted(0, "cut-timeout")
	second.unusable(0)
	e.kept(before)
}
