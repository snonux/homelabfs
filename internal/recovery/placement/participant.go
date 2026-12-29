package placement

import (
	"context"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// Local is one node's local state as the participant side drives it.
//
// Load and Store keep one durable answer per idempotency key. Append adds
// one record to the node's own origin stream durably and returns its exact
// bytes; it must be idempotent per operation. Promise persists the attempt's
// promise (RC07) and returns ErrSuperseded when a higher one is held.
// Quiesce runs at A only: it stops new grants once a step of A that runs has
// ended, and returns ErrNotReady
// until a slot of A's own that was open then is published or resolved; it is
// asked again until it answers. CloseOrigin runs at W only, Catchup and
// Readiness at D only; their ok results report "not yet". Install verifies and
// installs (VerifyInstall, then transition.InstallLocal with the node's roles)
// and returns the installation digest. Serve is V1: at A it reopens grants.
type Local interface {
	Launch() record.Launch
	Load(ctx context.Context, k transition.Key) (Answer, bool, error)
	Store(ctx context.Context, k transition.Key, a Answer) error
	Append(ctx context.Context, operation record.UUID, payload any) ([]byte, error)
	Promise(ctx context.Context, pred record.NormalAuthority, p record.TransitionPromise) error
	Quiesce(ctx context.Context, q Quiesce) (Quiesced, error)
	CloseOrigin(ctx context.Context, c OriginClose) (record.NormalRef, []record.NormalCut, bool, error)
	Catchup(ctx context.Context, c Catchup) (Receipt, bool, error)
	Readiness(ctx context.Context, r ReadinessRequest) (record.PlacementReadiness, bool, error)
	Install(in Install) (record.Hash, error)
	Reverify(ctx context.Context, successor record.Hash) error
	Serve(ctx context.Context, attempt record.UUID, manifest record.NormalRef) error
}

// Participant is the node side of the placement profile's per-participant
// steps. A request for another incarnation is ErrUnreachable; a key already
// answered is answered again from the stored answer, never re-applied.
type Participant struct{ Local Local }

// Handle answers one request.
func (p *Participant) Handle(ctx context.Context, k transition.Key, to record.Launch, r Request) (Answer, error) {
	self := p.Local.Launch()
	if to != self {
		return Answer{}, fmt.Errorf("%w: %s is not incarnation %s", ErrUnreachable, self.Node, to.Incarnation)
	}
	if a, ok, err := p.Local.Load(ctx, k); err != nil || ok {
		return a, err
	}
	a, err := p.apply(ctx, k, r)
	if err != nil {
		return Answer{}, err
	}
	a.Launch = self
	if a.Digest == (record.Hash{}) && a.Ref != nil {
		a.Digest = ackDigest(k.Code, self, *a.Ref)
	}
	if err := p.Local.Store(ctx, k, a); err != nil {
		return Answer{}, err
	}
	return a, nil
}

// apply runs the step's local effect once.
func (p *Participant) apply(ctx context.Context, k transition.Key, r Request) (Answer, error) {
	self := p.Local.Launch()
	switch {
	case r.Catchup != nil:
		rc, ready, err := p.Local.Catchup(ctx, *r.Catchup)
		if err != nil || !ready {
			return Answer{}, notReady(err)
		}
		return Answer{Receipt: &rc, Digest: ackDigest(k.Code, self, rc)}, nil
	case r.Quiesce != nil:
		q, err := p.Local.Quiesce(ctx, *r.Quiesce)
		if err != nil {
			return Answer{}, err
		}
		if err := reaches(q.Boundary, q.IssuedThrough); err != nil && (q.Head == nil || !errors.Is(err, ErrNotReady)) {
			return Answer{}, err
		}
		if !q.settled(self.Node) {
			return Answer{}, ErrNotReady
		}
		return Answer{Quiesced: &q, Digest: ackDigest(k.Code, self, q)}, nil
	case r.Close != nil:
		ref, boundary, ok, err := p.Local.CloseOrigin(ctx, *r.Close)
		if err != nil || !ok {
			return Answer{}, notReady(err)
		}
		if err := reaches(boundary, r.Close.IssuedThrough); err != nil {
			return Answer{}, err
		}
		return Answer{Ref: &ref, Boundary: boundary, Digest: ackDigest(k.Code, self, closeContent{ref, boundary})}, nil
	case r.Readiness != nil:
		pr, ready, err := p.Local.Readiness(ctx, *r.Readiness)
		if err != nil || !ready {
			return Answer{}, notReady(err)
		}
		return p.appended(ctx, k, pr)
	case r.Promise != nil:
		if err := p.Local.Promise(ctx, r.Promise.Predecessor, r.Promise.Promise); err != nil {
			return Answer{}, err
		}
		return p.appended(ctx, k, r.Promise.Promise)
	case r.Manifest != nil:
		return p.appended(ctx, k, *r.Manifest)
	case r.Install != nil:
		d, err := p.Local.Install(*r.Install)
		return Answer{Digest: d}, err
	case r.Reverify != nil:
		return Answer{Digest: ackDigest(k.Code, self, *r.Reverify)}, p.Local.Reverify(ctx, *r.Reverify)
	case r.Serve != nil:
		return Answer{Digest: ackDigest(k.Code, self, *r.Serve)}, p.Local.Serve(ctx, k.Attempt, *r.Serve)
	}
	return Answer{}, fmt.Errorf("placement: empty participant request")
}

// reaches: the highest cut is the issued frontier. An answer is kept for good,
// so one that the controller would refuse is not given: below the frontier a
// slot is still open, and above it the node contradicts itself.
func reaches(cuts []record.NormalCut, issued uint64) error {
	switch top := highest(cuts); {
	case top < issued:
		return ErrNotReady
	case top > issued:
		return fmt.Errorf("placement: a cut at %d is above the issued frontier %d", top, issued)
	}
	return nil
}

type closeContent struct {
	Ref      record.NormalRef
	Boundary []record.NormalCut
}

func notReady(err error) error {
	if err != nil {
		return err
	}
	return ErrNotReady
}

// appended appends one payload under the key's operation identity and
// returns its bytes and ref.
func (p *Participant) appended(ctx context.Context, k transition.Key, payload any) (Answer, error) {
	frame, err := p.Local.Append(ctx, operationFor(k), payload)
	if err != nil {
		return Answer{}, err
	}
	ref, err := record.NormalReference(frame)
	if err != nil {
		return Answer{}, err
	}
	return Answer{Ref: &ref, Frame: frame}, nil
}

// VerifyInstall is the check an I3 participant runs before it installs
// anything: the kind-28 graph verifies (both copies, both authorities, every
// promise and the readiness record) and it is the graph of exactly this
// installation.
func VerifyInstall(in Install) (record.PlacementTransition, error) {
	m, err := record.VerifyPlacementTransition(in.Graph)
	if err != nil {
		return m, fmt.Errorf("%w: %v", transition.ErrInstallLocal, err)
	}
	succ, err := record.NormalAuthorityHash(in.Installation.Authority)
	if err != nil || succ != m.Successor || m.Transition != in.Installation.Attempt || len(in.Installation.Predecessors) != 1 {
		return m, fmt.Errorf("%w: manifest is not this installation's", transition.ErrInstallLocal)
	}
	pred, err := record.NormalAuthorityHash(in.Installation.Predecessors[0])
	if err != nil || pred != m.Predecessor || in.Installation.Promise.Transition != m.Transition {
		return m, fmt.Errorf("%w: predecessor or promise is not the manifest's", transition.ErrInstallLocal)
	}
	return m, nil
}
