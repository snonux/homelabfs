package viewcontrol

import (
	"sort"

	"git.buetow.org/homelabfs/internal/guestbridge"
)

// Fence of an observer that never stopped (task w35, zq3-r38 R38-3).
//
// In zq3-r38 T9 the armed CALL's lost reply blocked m0 while m0 still held
// two leases. The record gives the count, not the kinds. If they were its
// own observation leases, its MKDIR was admitted beside them (vj4,
// self_conflict.go) and they stayed active on the pre-MKDIR cut. Whatever
// their kind, the blocked guest never released them: its view worker stopped at
// VIEW_WAIT and its cleanup worker keeps its leases once control->error is
// set (patch 0004 hfs_mmap_cleanup; r35 pre-mortem PM-7). 5.3 s later m1's
// re-read hit expectedMismatch; m0's leases on the older cut made that
// recall all-domain (mismatch_scope.go), and it waited in RECALL for a
// STOPPED that m0 could never send. The 0a4 fence (participant_fence.go)
// does not apply in RECALL: it needs the session's certified STOPPED and no
// active lease. So m1's reply waits ended ETIMEDOUT and `Recall` stayed
// true. internal/viewcontrol is byte-identical in the r35 and r38 daemons
// (5ecabfd8, 43fbbcf5); in zq3-r36 m0 simply held no lease when it blocked.
//
// A recall may leave a participant out only if that participant can no
// longer serve anything. The host has no explicit signal that a guest
// session blocked itself (hfs_session_block is guest-local), and silence
// alone proves nothing: a paused or starved guest comes back. So the
// controller never merely ignores a silent participant. It FENCES it, in
// one protected write that also REVOKES its leases, and only when the
// leases it holds are of a kind that needs no STOPPED:
//
//   - the recall is in RECALL and the session owes its STOPPED (neither
//     learned nor archived);
//   - every active lease of the session is an observation lease (Targeted
//     DOMAIN READ). Such a lease authorizes no PTE (mappings fault under
//     PAGE leases) and publishes no cache that STOP must revoke; its holder
//     reads through RPCs (observation_release.go and self_conflict.go have
//     the guest-side argument, on which je4's recall-free release and vj4's
//     self admission already rest). A PAGE, OBJECT, EXCLUSIVE_DIRTY or
//     untargeted lease can carry PTEs, published cache or dirty bytes, and
//     only a certified STOPPED proves those gone (hfs_mmap_fail: "closes
//     admission, not a declaration of physical STOPPED"). A session holding
//     one is never fenced here; the recall keeps waiting for it;
//   - the session has no open reservation, so no dirty byte is lost;
//   - its view worker sent nothing (no VIEW_POLL, no VIEW_ACK) for
//     StalledParticipantBound, the 0a4 bound of two guest transport
//     windows, counted from its last such request if this controller saw
//     one, else from the controller's first sight of the phase. A live
//     view worker reposts VIEW_WAIT every 10 ms, so a loaded or slow guest
//     is not fenced; one that sent nothing for 60 s has stopped or is
//     paused.
//
// The fence is what makes a wrong guess safe. From the protected write on,
// every request of the session is refused with ErrSessionFenced, for good:
// its poll, its acquisitions and every CALL, GETATTR, LOOKUP and READ. Its
// leases are inactive, so nothing is served under them and no peer waits
// for them again. A guest that was only paused therefore cannot serve a
// read from its old cut when it resumes: an observation holds no PTE and no
// cache, and each read it tries is refused by the host; its view worker's
// next VIEW_WAIT fails and blocks the mount. The fence is recorded in the
// ledger (Fenced, with phase RECALL and the revoked lease IDs) and in the
// recall history. An operator can retire the session later (fh4).
//
// The runtime Facts check such a fence on their own (controlledruntime
// facts.go validFenced): without an archived STOPPED they accept it only
// for phase RECALL, with every revoked lease still in the ledger an
// inactive observation lease of that session and no open reservation left.
// A binary before w35 refuses a ledger holding one, since it requires the
// archived STOPPED of every unretired fence.

// unstoppedFencePhase is the recall phase in which a participant can be
// fenced without its STOPPED.
const unstoppedFencePhase = "RECALL"

// ObservationLease reports whether a lease is a guest observation: a
// Targeted DOMAIN READ lease. It is exported for the runtime Facts' check
// of an unstopped fence; it grants nothing by itself.
func ObservationLease(lease guestbridge.ViewLease, targeted bool) bool {
	return targeted && lease.Access.Kind == "DOMAIN" && lease.Mode == "READ"
}

// owesStopped reports whether session's STOPPED of recall r is neither
// learned nor archived as accepted.
func (c *Controller) owesStopped(r *recallState, session string) bool {
	sequence, ok := eventSequence(r, session)
	if !ok {
		return false
	}
	scope := c.state.Domains[session].Domain.Scope
	learned := len(r.Acks[session+"/STOPPED/"+stringNumber(sequence)]) != 0
	archived := c.state.AckArchive[archiveKey(scope, acknowledgement{Recall: r.ID, Phase: "STOPPED", Sequence: sequence})] != ""
	return !learned && !archived
}

// unstoppedFenceable applies every condition of the unstopped fence but
// the silence (see the file comment). It never changes state.
func (c *Controller) unstoppedFenceable(r *recallState, session string) bool {
	if r.Phase != unstoppedFencePhase || !c.owesStopped(r, session) || c.ownReservationOpen(session) {
		return false
	}
	for _, l := range c.state.Leases {
		if l.Active && l.Lease.Scope.Session == session && !ObservationLease(l.Lease, l.Targeted) {
			return false
		}
	}
	return true
}

// observerSilentFor reports whether session's view worker has been silent
// for StalledParticipantBound, counted from its last request if this
// controller saw one (it may be older than the recall: a blocked guest
// stopped polling before its peer's recall began), else from the first
// sight of the phase. After a reopen, Disconnect or Recover nothing was
// seen yet, so the bound restarts with the phase clock.
func (c *Controller) observerSilentFor(session string) bool {
	c.absorbPulse(session)
	since, seen := c.lastSeen[session]
	if !seen {
		since = c.phaseSince()
	}
	return !c.clock().Before(since.Add(StalledParticipantBound))
}

// revokeLeases deactivates every active lease of session and returns their
// sorted IDs. The 0a4 fence finds none (fenceable); the unstopped fence
// revokes the session's observation leases with it.
func (c *Controller) revokeLeases(session string) []string {
	var revoked []string
	for id, l := range c.state.Leases {
		if l.Active && l.Lease.Scope.Session == session {
			l.Active = false
			c.state.Leases[id] = l
			revoked = append(revoked, id)
		}
	}
	sort.Strings(revoked)
	return revoked
}

// validUnstopped checks an unretired fence without an archived STOPPED: it
// was made in RECALL, the session has no open reservation, and every lease
// it revoked that still has a row is an inactive observation lease of the
// session.
func (s ledger) validUnstopped(session string, f fencedSession) bool {
	if f.Phase != unstoppedFencePhase {
		return false
	}
	for _, r := range s.Reservations {
		if r.Status != "CLOSED" && r.Reservation.Scope.Session == session {
			return false
		}
	}
	for _, id := range f.Revoked {
		l, ok := s.Leases[id]
		if ok && (l.Active || l.Lease.Scope.Session != session || !ObservationLease(l.Lease, l.Targeted)) {
			return false
		}
	}
	return true
}
