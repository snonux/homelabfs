package fsservice

import (
	"context"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/storage"
)

// RetirementRequest identifies the exact orphan and current selected history.
// Pins includes every active and drained obligation; Releases binds prior drains. A new Workspace UUID
// is never evidence that old kernel references, descriptors or mappings ended.
type RetirementRequest struct {
	Authority  record.Authority
	Generation fsapi.UUID
	Through    record.FrameRef
	Object     storage.Object
	Pins       []storage.Pin
	Releases   []record.FrameRef
}

// RetirementProof binds authenticated retention and old-generation cache fencing
// to the request. Fence must cover every supplied active pin, including caches,
// mappings and transferred descriptors, not merely a stopped daemon process.
type RetirementProof struct {
	Through                      record.FrameRef
	Generation, OwnerIncarnation fsapi.UUID
	Object                       fsapi.ObjectID
	Revision, LedgerRevision     uint64
	Retention                    record.FrameRef
	Fence                        *record.FrameRef
	Lease                        RetirementLease
}

// RetirementLease keeps retirement/fence/retention authority stable through apply.
// Release ends the reservation after success or failure and must not reenter Service.
type RetirementLease interface{ Release() }

// ReclamationPolicy verifies current authoritative retirement/fence/retention
// evidence and retains it through the ensuing protected release/reclaim. It must
// independently authenticate reference contents, history, coverage, ownership and
// current exclusion; a syntactically valid FrameRef or changed UUID is no proof.
// Busy/WouldBlock conservatively retain resources. Other errors block serving.
// No production verifier is supplied. Protocol.Authorize must independently
// verify the selected lifetime effects during online apply and every recovery.
type ReclamationPolicy interface {
	AuthorizeRetirement(context.Context, RetirementRequest) (RetirementProof, error)
}

// reap offers the given objects for reclaim (S4a A4): a command passes the
// objects it unlinked or whose last reference it dropped. Each candidate
// costs one Stat and one read of its own pins; nothing scans the catalog
// or the journal. Objects that are linked, referenced, held by a lifetime
// or the root are skipped.
func (s *Service) reap(ctx context.Context, candidates ...fsapi.ObjectID) error {
	if s.config.Reclamation == nil {
		return nil
	}
	for _, id := range candidates {
		if err := s.reapOne(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

// reapPage is how many orphans a sweep reads per step.
const reapPage = 64

// sweep offers every orphan of the catalog for reclaim, in ID order, page
// by page from the store's orphan set (the explicit Reap command).
func (s *Service) sweep(ctx context.Context) error {
	if s.config.Reclamation == nil {
		return nil
	}
	var after fsapi.ObjectID
	for {
		page, err := s.applied.Store.Orphans(ctx, after, reapPage)
		if err != nil {
			return s.block(err)
		}
		if err = s.reap(ctx, page...); err != nil {
			return err
		}
		if len(page) < reapPage {
			return nil
		}
		after = page[len(page)-1]
	}
}

func (s *Service) reapOne(ctx context.Context, id fsapi.ObjectID) error {
	object, err := s.applied.Store.Stat(ctx, id)
	if errors.Is(err, fsapi.NotFound) {
		return nil
	}
	if err != nil {
		return s.block(err)
	}
	if object.Attr.Object == s.config.Storage.Root || object.Attr.Nlink != 0 || len(object.References) != 0 || s.lifetimes[object.Attr.Object] != nil {
		return nil
	}
	pins, err := s.applied.Store.PinsOf(ctx, id)
	if err != nil {
		return s.block(err)
	}
	request, active, releases := s.retirementRequest(object, pins)
	return s.reapObject(ctx, request, active, releases)
}

func (s *Service) retirementRequest(object storage.Object, pins []storage.Pin) (RetirementRequest, []storage.Pin, []record.FrameRef) {
	if len(pins) == 0 {
		pins = nil
	}
	request := RetirementRequest{Authority: s.config.Authority, Generation: s.config.Workspace.ID, Through: s.selection.Through, Object: object, Pins: pins}
	request.Authority.Members = append([]fsapi.UUID(nil), request.Authority.Members...)
	// Pass an independently owned object image to the external verifier.
	request.Object.References = append([]storage.Reference(nil), object.References...)
	request.Object.Text = append([]byte(nil), object.Text...)
	if object.Parent != nil {
		parent := *object.Parent
		request.Object.Parent = &parent
	}
	releases := append([]record.FrameRef(nil), s.releases[object.Attr.Object]...)
	request.Releases = append([]record.FrameRef(nil), releases...)
	var active []storage.Pin
	for _, pin := range request.Pins {
		if pin.Active {
			active = append(active, pin)
		}
	}
	return request, active, releases
}
func (s *Service) reapObject(ctx context.Context, request RetirementRequest, active []storage.Pin, releases []record.FrameRef) error {
	proof, e := s.config.Reclamation.AuthorizeRetirement(ctx, request)
	if proof.Lease != nil {
		defer proof.Lease.Release()
	}
	if proof.Fence != nil {
		fence := *proof.Fence
		proof.Fence = &fence
	}
	if errors.Is(e, fsapi.Busy) || errors.Is(e, fsapi.WouldBlock) {
		return nil
	}
	if e != nil {
		return s.block(e)
	}
	if proof.Lease == nil || proof.Generation != s.config.Workspace.ID || proof.OwnerIncarnation != s.config.Authority.OwnerIncarnation || proof.Through != s.selection.Through || proof.Object != request.Object.Attr.Object || proof.Revision != request.Object.Attr.Revision || proof.LedgerRevision != request.Object.LedgerRevision || !validEvidence(proof.Retention) || len(active) > 0 && (proof.Fence == nil || !validEvidence(*proof.Fence)) {
		return s.block(fsapi.Permission)
	}
	for _, pin := range active {
		op, e := s.newUUID()
		if e != nil {
			return e
		}
		if e = s.protect(ctx, op, record.HandleRelease{Pin: pin.ID, Object: pin.Object, ServingGeneration: pin.Generation, Incarnation: pin.Incarnation, Reason: 2, Fence: proof.Fence}); e != nil {
			return e
		}
		releases = append(releases, s.selection.Through)
	}
	return s.journalReclaim(ctx, record.Reclaim{Object: request.Object.Attr.Object, ExpectedObjectRevision: request.Object.Attr.Revision, ExpectedLedgerRevision: request.Object.LedgerRevision, Retention: proof.Retention, PinsReleased: releases}, request.Object.Attr.Size)
}

// journalReclaim protects the reclaim of an authorized object of that logical
// size.
func (s *Service) journalReclaim(ctx context.Context, reclaim record.Reclaim, size int64) error {
	op, err := s.newUUID()
	if err != nil {
		return err
	}
	_, fits, err := s.reclaimSize(op, reclaim)
	if err != nil {
		return err
	}
	if fits {
		err = s.protect(ctx, op, reclaim)
	} else {
		var done bool
		if done, err = s.shortReclaim(ctx, op, reclaim); err == nil && !done {
			s.orphanStays(reclaim.Object, size, true)
			return nil
		}
	}
	if err != nil {
		return err
	}
	delete(s.releases, reclaim.Object)
	s.settle(reclaim.Object)
	s.orphanStays(reclaim.Object, 0, false)
	return nil
}

// shortReclaim protects a reclaim whose object has more releases than one
// frame cites, with the newest of them (task ac5). Leaving the older ones
// out loses no proof: every release is a protected frame of its own, and the
// store refuses the reclaim while a pin is active. Nobody charged the room
// for this frame (laterFrames), so it is admitted beside all that is owed:
// the long list as a growing command, because it can take the room of
// hundreds of removes; else the newest release alone, as a removing command.
// Without that room done is false: the object stays an orphan, and the
// command or start that offered it goes on.
func (s *Service) shortReclaim(ctx context.Context, op fsapi.UUID, reclaim record.Reclaim) (done bool, err error) {
	// It is owed no more. laterFrames never charged a reclaim that does not
	// fit; one that fitted then can have got a late pin since (oweCitation).
	// No test holds this line.
	s.settle(reclaim.Object)
	for _, try := range []struct {
		tier journalTier
		most int
	}{{growingTier, record.MaxArray}, {removingTier, 1}} {
		short, fits, err := s.newestCited(op, reclaim, try.most)
		if err != nil {
			return false, err
		}
		if !fits {
			break
		}
		if err = s.protectTier(ctx, try.tier, op, nil, short); err == nil {
			return true, nil
		}
		// A failed append can be NoSpace too, but it blocks. The look at the
		// state is extra caution, which no test holds: the failed writer would
		// refuse the second form as well.
		if !errors.Is(err, fsapi.NoSpace) || s.State() == Blocked {
			return false, err
		}
	}
	s.unused(op)
	return false, nil
}

// newestCited is r with only the newest of its citations: at most most, and
// no more than a segment holds. fits is false when a segment cannot hold the
// frame even without citations.
func (s *Service) newestCited(op fsapi.UUID, r record.Reclaim, most int) (_ record.Reclaim, fits bool, err error) {
	cited := r.PinsReleased[max(0, len(r.PinsReleased)-most):]
	r.PinsReleased = cited
	size, fits, err := s.reclaimSize(op, r)
	if err != nil || fits {
		return r, fits, err
	}
	r.PinsReleased = nil
	bare, fits, err := s.reclaimSize(op, r)
	if err != nil || !fits {
		return r, false, err
	}
	// All citations are references to frames of this stream, of one size.
	each := (size - bare) / int64(len(cited))
	room := s.writer.Usage().SegmentBytes - segment.RotationBytes - bare
	r.PinsReleased = cited[len(cited)-int(room/each):]
	_, fits, err = s.reclaimSize(op, r)
	return r, fits, err
}

func validEvidence(r record.FrameRef) bool {
	return r.Position.Valid() && r.StreamKind == 1 && r.Reporter == nil && r.ReporterIncarnation == nil && r.SHA256 != ([32]byte{})
}

// startSweep offers every orphan once at start (task 265). Only a journal
// admission refusal (NoSpace or Quota from admitJournal, before any frame
// is appended) leaves its orphan, which keeps counting against the budget,
// and lets the open continue (S4 plan 2.1). Every error that blocked the
// service (a policy error, a failure after the first append, a store
// error), whatever its code, fails New: a block is never overwritten by
// Serving (review 265-1).
//
// The history report (task ec5) starts here: the sweep finds the orphans for
// whose shortened reclaim there is no room.
func (s *Service) startSweep(ctx context.Context) error {
	if err := s.startHistory(); err != nil {
		return err
	}
	defer s.publishHistory()
	err := s.sweep(ctx)
	if err == nil {
		return nil
	}
	if s.State() == Blocked {
		return fmt.Errorf("start sweep blocked the volume: %w", err)
	}
	if errors.Is(err, fsapi.NoSpace) || errors.Is(err, fsapi.Quota) {
		return nil
	}
	return err
}
