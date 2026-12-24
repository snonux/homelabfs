package fsservice

import (
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/storage"
)

// Status is an immutable local observation. Positions retain full journal
// identities; backing slots are separate redo counters. It confers no authority.
// Replica progress is deliberately absent: no normal protocol supplies it yet.
type Status struct {
	State           State
	WaitReason      string
	SourcePosition  fsapi.Position
	AppliedPosition fsapi.Position
	BackingSlots    uint64
	// Pass is the background checksum pass: passes completed, the last
	// one (start, end, overdue) and the block reason (S4a A6).
	Pass storage.PassStatus
	// Catalog is the last committed checkpoint record (S4b): live and
	// retired objects, live and removed names, active and released pins,
	// orphans and orphan bytes; Epoch 0 before the first commit.
	Catalog storage.Committed
	// KeptReservations counts the reservation files whose removal failed or
	// was not synced since the start; they count against
	// Limits.Reservations until a start removes them (task vb5).
	KeptReservations int
	// WritesRefused is why the journal takes no frame since the start
	// (segment.Writer.Refusal), or "". Clients get NoSpace for each reason.
	WritesRefused string
	// History is how much of each history limit is used (history_use.go,
	// task ec5), or nil without Config.ReportHistory.
	History *HistoryUse
}

// Status returns immediately without using the worker queue, storage, or mount.
// A snapshot is published only by the worker (or startup before worker launch).
func (s *Service) Status() Status {
	status := Status{State: Recovering, WaitReason: "starting"}
	if snapshot := s.status.Load(); snapshot != nil {
		status = *snapshot
	}
	if reason := s.stopReason.Load(); reason != nil {
		status.State = Blocked
		status.WaitReason = *reason
	}
	status.Pass = s.PassStatus()
	status.Catalog = s.catalogStatus()
	status.KeptReservations = int(s.kept.Load())
	if s.writer != nil {
		status.WritesRefused = s.writer.Refusal()
	}
	status.History = s.historyUse()
	return status
}

// BlockAdmission permanently rejects new and queued workload requests while
// preserving the worker, frontend lease and backing resources for inspection.
// Already running work retains ownership of its resources; this does not drain,
// cancel or repair it. Already parked waits can retain requests/resources until
// the worker wakes; this is neither a drain nor a fence. Only a separately
// admitted new service can reopen access.
func (s *Service) BlockAdmission(reason string) {
	if reason == "" {
		reason = "external-admission-stopped"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopFor(reason)
}

// The service becomes Blocked in two ways only, stopFor from any goroutine and setState from
// the worker, and both tell Config.Blocking first. TestBlockingHasNoOtherWay keeps it so.

// stopFor blocks the service for good. The first reason stays.
func (s *Service) stopFor(reason string) {
	s.blocking(reason)
	s.stopReason.CompareAndSwap(nil, &reason)
}

func (s *Service) blocking(reason string) {
	if f := s.config.Blocking; f != nil {
		f(reason)
	}
}

func (s *Service) setState(state State, reason string) {
	if state == Blocked {
		s.blocking(reason)
	}
	s.state.Store(uint32(state))
	s.publishStatus(reason)
}
func (s *Service) publishStatus(reason string) {
	s.status.Store(&Status{State: s.State(), WaitReason: reason, SourcePosition: s.observedSource, AppliedPosition: s.applied.Applied.Position, BackingSlots: s.applied.Slots})
}

// FinalRefusal reports whether the service refuses work for good (task 565).
// Blocked cannot end by itself: only a separately admitted new service
// reopens access, so a front end must answer a final error, not ask its
// clients to retry. cause is the code of the failure that blocked serving
// (NoSpace when an allowance ran out), or IO when no code is known.
// Recovering and Serving are not final.
func (s *Service) FinalRefusal() (cause fsapi.Errno, final bool) {
	if s.State() != Blocked {
		return fsapi.OK, false
	}
	cause = fsapi.Errno(s.blockCause.Load())
	if cause == fsapi.OK || !cause.Valid() {
		cause = fsapi.IO
	}
	return cause, true
}
