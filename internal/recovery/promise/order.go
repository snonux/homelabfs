package promise

import (
	"context"
	"errors"
	"fmt"
	"math"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// GrantReader is a linearizable per-volume grant read (coord.Client.GetGrant).
type GrantReader interface {
	GetGrant(context.Context, fsapi.UUID) (coord.Allocation, error)
}

// Outcome is the answer to one promise (Takeover.md RC01 P2 and P6).
type Outcome uint8

const (
	// Accepted: written and synced for every volume; acknowledge now.
	Accepted Outcome = iota + 1
	// Duplicate: every volume already holds these exact bytes at its top.
	Duplicate
	// Superseded: a floor is higher (or a counter floor did not match a
	// fresh grant); the attempt must rediscover. Result carries the floor.
	Superseded
	// Conflict: different promise bytes at equal counters; the attempt goes
	// to QUARANTINED. Result carries the stored promise.
	Conflict
	// NeedsOperator: a floor counter is exhausted (2^64-1).
	NeedsOperator
	// WaitingCoordination: a counter-floor match needs etcd, which is
	// unreachable.
	WaitingCoordination
)

var outcomeNames = map[Outcome]string{Accepted: "ACCEPTED", Duplicate: "DUPLICATE", Superseded: "SUPERSEDED", Conflict: "CONFLICT",
	NeedsOperator: "NEEDS_OPERATOR", WaitingCoordination: "WAITING(coordination)"}

func (o Outcome) String() string {
	if s, ok := outcomeNames[o]; ok {
		return s
	}
	return "UNKNOWN"
}

// Result is one promise answer. Epoch and Term are the refusing floor's
// effective counters (Superseded); Existing is the stored promise (Conflict).
type Result struct {
	Outcome     Outcome
	Epoch, Term uint64
	Existing    []byte
}

// decision is the P2 verdict for one volume.
type decision struct {
	l       Lineage
	outcome Outcome // Accepted, Duplicate, Superseded, Conflict, NeedsOperator
	grant   bool    // equal to a counter floor: needs a fresh grant match
	floor   Floor
}

// Promise applies a candidate promise to every volume of its predecessor
// authority pred, which the caller resolved from retained HFSNOBJ bytes (or a
// verified supplied object). If any volume refuses, nothing is written. On
// Accepted every needed file and its directory are synced. grants is used
// only for the counter-floor row; nil means etcd is unreachable.
func (s *Store) Promise(ctx context.Context, pred record.NormalAuthority, p record.TransitionPromise, grants GrantReader) (Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.usable(); err != nil {
		return Result{}, err
	}
	body, err := s.admit(pred, p)
	if err != nil {
		return Result{}, err
	}
	decisions := make([]decision, 0, len(pred.Volumes))
	for _, nv := range pred.Volumes {
		l := Lineage{pred.Cluster, pred.RecoveryGeneration, nv.Volume}
		v, err := s.ready(l)
		if err != nil {
			return Result{}, err
		}
		decisions = append(decisions, decide(l, v.floor, p, body))
	}
	if r, refused := combine(decisions); refused {
		return r, nil
	}
	if r, ok, err := s.matchGrants(ctx, pred, p, decisions, grants); !ok || err != nil {
		return r, err
	}
	return s.persist(ctx, decisions, p, body)
}

// admit validates the candidate against its predecessor and the node lineage
// and returns its canonical body.
func (s *Store) admit(pred record.NormalAuthority, p record.TransitionPromise) ([]byte, error) {
	if pred.Cluster != s.cfg.Cluster || pred.RecoveryGeneration != s.cfg.Generation {
		return nil, ErrForeignGeneration
	}
	h, err := record.NormalAuthorityHash(pred)
	if err != nil || h != p.PredecessorAuthority {
		return nil, fmt.Errorf("%w: predecessor authority hash", ErrInvalid)
	}
	if !validPromise(p) || len(pred.Volumes) == 0 {
		return nil, fmt.Errorf("%w: promise fields", ErrInvalid)
	}
	for _, nv := range pred.Volumes {
		if nv.Epoch >= p.Epoch {
			return nil, fmt.Errorf("%w: epoch %d does not exceed predecessor epoch %d", ErrInvalid, p.Epoch, nv.Epoch)
		}
	}
	body, err := record.EncodeTransitionPromise(p)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	return body, nil
}

// decide is the P2 table for one volume floor.
func decide(l Lineage, f Floor, p record.TransitionPromise, body []byte) decision {
	d := decision{l: l, floor: f}
	ef, tf := f.Effective()
	switch {
	case samePromise(f, body) && f.promiseAtTop():
		d.outcome = Duplicate
	case ef == math.MaxUint64 || tf == math.MaxUint64:
		d.outcome = NeedsOperator
	case p.Epoch > ef && p.Term > tf && (f.Promise == nil || p.RegistryRevision >= f.Promise.RegistryRevision):
		d.outcome = Accepted
	case p.Epoch == ef && p.Term == tf && f.promiseAtTop():
		d.outcome = Conflict
	case p.Epoch == ef && p.Term == tf:
		d.outcome, d.grant = Accepted, true
	default:
		d.outcome = Superseded
	}
	return d
}

// combine returns the strongest refusal, if any volume refuses.
func combine(ds []decision) (Result, bool) {
	var worst *decision
	rank := map[Outcome]int{Conflict: 3, NeedsOperator: 2, Superseded: 1}
	for i := range ds {
		if rank[ds[i].outcome] > 0 && (worst == nil || rank[ds[i].outcome] > rank[worst.outcome]) {
			worst = &ds[i]
		}
	}
	if worst == nil {
		return Result{}, false
	}
	r := Result{Outcome: worst.outcome}
	r.Epoch, r.Term = worst.floor.Effective()
	if worst.outcome == Conflict {
		r.Existing = append([]byte(nil), worst.floor.PromiseBytes...)
	}
	return r, true
}

// matchGrants implements the counter-floor row: if any volume sits exactly
// at a counter floor, every volume of pred needs a fresh grant at exactly the
// promise counters, and each counter-floored volume's grant configuration
// must equal that counter file's.
func (s *Store) matchGrants(ctx context.Context, pred record.NormalAuthority, p record.TransitionPromise, ds []decision, grants GrantReader) (Result, bool, error) {
	need := false
	for _, d := range ds {
		need = need || d.grant
	}
	if !need {
		return Result{}, true, nil
	}
	if grants == nil {
		return Result{Outcome: WaitingCoordination}, false, nil
	}
	for _, d := range ds {
		a, err := grants.GetGrant(ctx, d.l.Volume)
		if err != nil && !errors.Is(err, coord.ErrNotFound) {
			return Result{Outcome: WaitingCoordination}, false, nil
		}
		h := a.Grant.History
		ok := err == nil && a.Grant.Cluster == pred.Cluster && a.Grant.Volume == d.l.Volume && h.Generation == pred.RecoveryGeneration &&
			h.Epoch == p.Epoch && h.CoordinatorTerm == p.Term
		if ok && d.floor.Counter != nil && !d.floor.promiseAtTop() {
			ok = h.Configuration == d.floor.Counter.Configuration
		}
		if !ok {
			r := Result{Outcome: Superseded}
			r.Epoch, r.Term = d.floor.Effective()
			return r, false, nil
		}
	}
	return Result{}, true, nil
}

// persist writes every non-duplicate volume's promise file.
func (s *Store) persist(ctx context.Context, ds []decision, p record.TransitionPromise, body []byte) (Result, error) {
	wrote := false
	for _, d := range ds {
		if d.outcome == Duplicate {
			continue
		}
		b, err := encodePromiseFile(d.l, p)
		if err != nil {
			return Result{}, err
		}
		if err := s.writeEntry(ctx, d.l, promiseName(p.Epoch, p.Term), b); err != nil {
			return Result{}, s.fail(err)
		}
		v := s.volume(d.l)
		pc := p
		v.floor.Promise, v.floor.PromiseBytes = &pc, append([]byte(nil), body...)
		wrote = true
	}
	if !wrote {
		return Result{Outcome: Duplicate}, nil
	}
	return Result{Outcome: Accepted}, nil
}
