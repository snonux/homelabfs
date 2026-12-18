package fsservice

import (
	"context"
	"sync/atomic"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// LocalReclamation is the reclamation policy of the disposable local
// validation profile (task 265, docs/design/Storage-core-S4-plan.md 5). It
// grants the retirement of an orphan only when no pin of it is active and
// no front-end reference holds it, and answers Busy otherwise, so the
// orphan stays (and keeps counting against the budget) until a later
// trigger. It never fences: an active pin, also one of an earlier serving
// generation left by a crash, is never released by this policy (fail
// closed; such an orphan stays until a fenced reclaim, S6).
//
// The retention evidence is the request's own selected cut: in the
// disposable profile the local journal is the only copy, and nothing
// retains it elsewhere. It is not a production verifier.
type LocalReclamation struct {
	profile ValidationProfile
	held    atomic.Pointer[func(fsapi.ObjectID) bool]
}

// NewLocalReclamation returns the policy for the named disposable profile;
// New refuses it for a service with any other profile.
func NewLocalReclamation(profile ValidationProfile) (*LocalReclamation, error) {
	if !profile.Disposable || profile.Name == "" {
		return nil, fsapi.Permission
	}
	return &LocalReclamation{profile: profile}, nil
}

// SetReferences installs the front end's reference check: held reports
// whether a front-end reference (a held lookup or a call in flight) holds
// the object. It is called on the service's worker and must not call into
// the service. Before it is set (the start sweep, before the first serve)
// no front end can hold anything.
func (l *LocalReclamation) SetReferences(held func(fsapi.ObjectID) bool) {
	if held == nil {
		l.held.Store(nil)
		return
	}
	l.held.Store(&held)
}

type localLease struct{}

func (localLease) Release() {}

// AuthorizeRetirement implements ReclamationPolicy.
func (l *LocalReclamation) AuthorizeRetirement(_ context.Context, r RetirementRequest) (RetirementProof, error) {
	for _, pin := range r.Pins {
		if pin.Active {
			return RetirementProof{}, fsapi.Busy
		}
	}
	id := r.Object.Attr.Object
	if held := l.held.Load(); held != nil && (*held)(id) {
		return RetirementProof{}, fsapi.Busy
	}
	if !validEvidence(r.Through) {
		return RetirementProof{}, fsapi.Busy
	}
	return RetirementProof{Through: r.Through, Generation: r.Generation, OwnerIncarnation: r.Authority.OwnerIncarnation, Object: id,
		Revision: r.Object.Attr.Revision, LedgerRevision: r.Object.LedgerRevision, Retention: r.Through, Lease: localLease{}}, nil
}
