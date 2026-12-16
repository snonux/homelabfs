package viewcontrol

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/guestbridge"
)

// zq3-r38 R38-3 (task w35, unstopped_fence.go): T9's armed CALL blocked m0
// while m0 still held its own observation lease on the pre-MKDIR cut. m1's
// re-read then needed an EXPECTED_TARGET recall, which was all-domain
// because of that lease, and m0, whose view worker had stopped, never
// acknowledged STOPPED.

// r38Gap is the time between m0's last view-worker request and m1's
// re-read in zq3-r38.
const r38Gap = 5300 * time.Millisecond

// r38Recall replays T9 up to the wedged recall: m1 has an installed view
// and is idle; m0 holds an observation (its view worker polls), its own
// MKDIR is admitted beside that lease (vj4) and then m0 sends nothing: no
// poll, no ACK and no release, as the blocked guest. r38Gap later m1's
// re-read starts the all-domain recall with both participants and, with
// m1Stopped, m1 acknowledges STOPPED (acks=1). It returns the clock, m0's
// lease and m1's ticket.
func r38Open(t *testing.T, r *rig, m1Stopped bool) (func(time.Duration), *guestbridge.ViewLease, guestbridge.Ticket) {
	t.Helper()
	advance := r.testClock()
	installed := r.observeReleased(1)
	held := r.observeCurrent(0, guestbridge.ViewAccess{Kind: "DOMAIN"})
	r.poll(0)
	r.mkdir(0, "t9-lost-reply")
	if n := r.selfAdmissions(); n != 1 {
		t.Fatalf("m0's MKDIR beside its own observation: %d self admissions, want 1", n)
	}
	advance(r38Gap)
	ticket := r.staleAcquire(1, installed.Target)
	r.requireRecallScope(t, "", 0, 1)
	if m1Stopped {
		r.ack(1, "STOPPED", r.emptyManifest())
	}
	r.requirePhase("RECALL")
	return advance, held, ticket
}

// r38Recall is the wedged recall as zq3-r38 showed it: m1's STOPPED is in.
func r38Recall(t *testing.T, r *rig) (func(time.Duration), *guestbridge.ViewLease, guestbridge.Ticket) {
	t.Helper()
	return r38Open(t, r, true)
}

// TestUnstoppedFenceRevokesLeaseInItsOwnWrite: the fence itself
// deactivates the lease. m1 has not sent its STOPPED, so the recall stays
// in RECALL after the fence and no quiesce has run (quiesceParticipants
// would deactivate every lease of an all-domain recall and hide a missing
// revocation). The lease must be inactive at once, in memory and in the
// protected ledger.
func TestUnstoppedFenceRevokesLeaseInItsOwnWrite(t *testing.T) {
	r := newZQ3Rig(t, 0)
	advance, held, _ := r38Open(t, r, false)
	advance(StalledParticipantBound)
	r.poll(1)
	r.requireFenced(0)
	r.requirePhase("RECALL")
	if r.leaseActive(held) {
		t.Fatal("the fence left m0's observation lease active")
	}
	r.controller.mu.Lock()
	defer r.controller.mu.Unlock()
	raw, err := r.controller.rawState()
	must(t, err)
	var saved ledger
	must(t, json.Unmarshal(raw, &saved))
	if l, ok := saved.Leases[held.ID]; !ok || l.Active || !saved.validFenced() {
		t.Fatalf("protected ledger after the fence: lease %+v present %v, validFenced %v", l, ok, saved.validFenced())
	}
}

// TestStoppedParticipantSilentInRecallIsNotFenced (negative): m0 sent its
// STOPPED and then went silent while the recall still waits in RECALL for
// m1's. m0 owes nothing in this phase, so ten bounds of silence do not
// fence it; the 0a4 fence decides about it in the later phases.
func TestStoppedParticipantSilentInRecallIsNotFenced(t *testing.T) {
	r := newZQ3Rig(t, 0)
	advance, held, _ := r38Open(t, r, false)
	r.ack(0, "STOPPED", r.emptyManifest())
	advance(10 * StalledParticipantBound)
	r.poll(1)
	r.requireNotFenced(0)
	r.requireRecallScope(t, "", 0, 1)
	r.requirePhase("RECALL")
	if !r.leaseActive(held) {
		t.Fatal("m0's lease was revoked although m0 was not fenced")
	}
}

// fenceR38 lets m0's silence reach StalledParticipantBound and requires
// m1's next poll to fence m0, not one millisecond earlier.
func fenceR38(r *rig, advance func(time.Duration)) {
	r.t.Helper()
	advance(StalledParticipantBound - r38Gap - time.Millisecond)
	r.poll(1)
	r.requireNotFenced(0)
	r.requirePhase("RECALL")
	advance(time.Millisecond)
	r.poll(1)
	r.requireFenced(0)
}

// TestZQ3R38BlockedObserverIsFencedOutOfRecall is the r38 shape. Before
// w35 the recall stayed in RECALL with acks=1 for good. Now, once m0's
// view worker has been silent for StalledParticipantBound, m1's poll
// fences m0 and revokes its observation lease in one write, the recall
// completes with m1 alone, m1's stale ticket is answered and its next
// observation is granted on the current cut. Only m1's fence advances.
func TestZQ3R38BlockedObserverIsFencedOutOfRecall(t *testing.T) {
	r := newZQ3Rig(t, 0)
	advance, held, ticket := r38Recall(t, r)
	fenceR38(r, advance)
	if r.leaseActive(held) {
		t.Fatal("the fenced m0's observation lease is still active")
	}
	r.finishMismatch(t, 1, ticket)
	r.observeCurrent(1, guestbridge.ViewAccess{Kind: "DOMAIN"})
	r.requireFences(1, 2)
	r.requireFenceRecorded(0, "RECALL")
	r.controller.mu.Lock()
	row := r.controller.state.Fenced[r.scopes[0].Session]
	r.controller.mu.Unlock()
	if len(row.Revoked) != 1 || row.Revoked[0] != held.ID {
		t.Fatalf("fence row %+v, want the revoked lease %s", row, held.ID)
	}
}

// TestZQ3R38ResumedObserverCannotReadOldCut: the silent m0 was only paused
// and comes back after the fence. Nothing of it is served again: its poll,
// an observation expecting its old view, a GETATTR of its root and any
// other CALL all get an Unavailable error, and a later recall issues it no
// event. The fence survives a controller reopen.
func TestZQ3R38ResumedObserverCannotReadOldCut(t *testing.T) {
	r := newZQ3Rig(t, 0)
	advance, held, ticket := r38Recall(t, r)
	fenceR38(r, advance)
	r.finishMismatch(t, 1, ticket)
	r.requireRefusedAfterFence(0)
	old := map[string]any{"request": r.ticket(0), "domain": r.domains[0], "access": guestbridge.ViewAccess{Kind: "DOMAIN"}, "mode": "READ", "target": held.Target}
	if reply, err := r.execute(0, "VIEW_ACQUIRE", old); !errors.Is(err, fsapi.Unavailable) {
		t.Fatalf("resumed m0 observation on its old cut: %s %v, want an Unavailable error", reply, err)
	}
	getattr := r.originalCall(0, "GETATTR", map[string]any{"object": r.roots[0]})
	if reply, err := r.execute(0, "CALL", getattr); !errors.Is(err, fsapi.Unavailable) {
		t.Fatalf("resumed m0 GETATTR: %s %v, want an Unavailable error", reply, err)
	}
	r.reopen()
	if _, err := r.tryExchange(0, "VIEW_POLL", map[string]any{"domain": r.domains[0], "after_sequence": 0}); !errors.Is(err, fsapi.Unavailable) {
		t.Fatalf("m0 poll after reopen: %v, want an Unavailable error", err)
	}
	r.requireNoEventAfterFence(0)
}

// TestZQ3R38SlowLiveObserverIsNeverFenced (negative): the same recall with
// a loaded but live m0. Its view worker gets a poll through only once per
// bound minus one second and it has not stopped yet. Over five bounds it
// is never fenced or skipped: the recall keeps both participants and
// waits, m0's lease stays active, and m0's late STOPPED still completes
// the recall with both domains.
func TestZQ3R38SlowLiveObserverIsNeverFenced(t *testing.T) {
	r := newZQ3Rig(t, 0)
	advance, held, ticket := r38Recall(t, r)
	for range 5 {
		advance(StalledParticipantBound - r38Gap - time.Second)
		r.poll(1)
		r.poll(0)
		advance(r38Gap)
		r.poll(1)
		r.requireNotFenced(0)
		r.requireRecallScope(t, "", 0, 1)
		r.requirePhase("RECALL")
	}
	if !r.leaseActive(held) {
		t.Fatal("a live m0's lease was revoked without its STOPPED")
	}
	r.finishMismatch(t, 1, ticket)
	r.requireFences(2, 2)
}

// TestUnstoppedFenceConditions (negative): a participant silent in RECALL
// for ten bounds is fenced only if all it holds are observation leases and
// it has no open reservation. Any lease that can carry PTEs, published
// cache or dirty bytes keeps the recall waiting for its STOPPED.
func TestUnstoppedFenceConditions(t *testing.T) {
	lease := func(change func(*leaseState)) func(*rig, string) {
		return func(r *rig, id string) {
			l := r.controller.state.Leases[id]
			change(&l)
			r.controller.state.Leases[id] = l
		}
	}
	for _, tc := range []struct {
		name   string
		change func(*rig, string)
	}{
		{"untargeted lease", lease(func(l *leaseState) { l.Targeted = false })},
		{"PAGE lease", lease(func(l *leaseState) { l.Lease.Access.Kind = "PAGE" })},
		{"OBJECT lease", lease(func(l *leaseState) { l.Lease.Access.Kind = "OBJECT" })},
		{"EXCLUSIVE_DIRTY lease", lease(func(l *leaseState) { l.Lease.Mode = "EXCLUSIVE_DIRTY" })},
		{"open reservation", func(r *rig, _ string) {
			var s reservationState
			s.Status, s.Reservation.ID, s.Reservation.Scope = "RESERVED", "w35", r.scopes[0]
			r.controller.state.Reservations["w35"] = s
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newZQ3Rig(t, 0)
			advance, held, _ := r38Recall(t, r)
			r.controller.mu.Lock()
			tc.change(r, held.ID)
			r.controller.mu.Unlock()
			advance(10 * StalledParticipantBound)
			r.poll(1)
			r.requireNotFenced(0)
			r.requireRecallScope(t, "", 0, 1)
			r.requirePhase("RECALL")
		})
	}
}

// TestUnstoppedFenceLedgerValidation: a reopened ledger accepts a fence
// without an archived STOPPED only in the exact shape the controller
// writes.
func TestUnstoppedFenceLedgerValidation(t *testing.T) {
	r := newZQ3Rig(t, 0)
	advance, held, _ := r38Recall(t, r)
	fenceR38(r, advance)
	m0 := r.scopes[0].Session
	r.controller.mu.Lock()
	defer r.controller.mu.Unlock()
	saved := r.controller.state
	for _, tc := range []struct {
		name   string
		change func(*ledger)
		want   bool
	}{
		{"as written", func(*ledger) {}, true},
		{"revoked row already compacted", func(l *ledger) { delete(l.Leases, held.ID) }, true},
		{"fenced in a later phase", func(l *ledger) { f := l.Fenced[m0]; f.Phase = "DRAIN"; l.Fenced[m0] = f }, false},
		{"revoked lease active", func(l *ledger) { s := l.Leases[held.ID]; s.Active = true; l.Leases[held.ID] = s }, false},
		{"revoked lease is a PAGE lease", func(l *ledger) { s := l.Leases[held.ID]; s.Lease.Access.Kind = "PAGE"; l.Leases[held.ID] = s }, false},
		{"revoked lease untargeted", func(l *ledger) { s := l.Leases[held.ID]; s.Targeted = false; l.Leases[held.ID] = s }, false},
		{"open reservation", func(l *ledger) {
			var s reservationState
			s.Status, s.Reservation.Scope = "RESERVED", r.scopes[0]
			l.Reservations["w35"] = s
		}, false},
	} {
		l := saved
		l.Leases, l.Fenced, l.Reservations = cloneMap(saved.Leases), cloneMap(saved.Fenced), cloneMap(saved.Reservations)
		tc.change(&l)
		if got := l.validFenced(); got != tc.want {
			t.Errorf("%s: validFenced %v, want %v", tc.name, got, tc.want)
		}
	}
}

func cloneMap[K comparable, V any](m map[K]V) map[K]V {
	out := make(map[K]V, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}
