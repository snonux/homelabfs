package promise

import (
	"context"
	"errors"
	"fmt"
	"math"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/ctxlock"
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
	// unreachable. That passes by itself; a read that etcd denies and a damaged
	// grant are errors (ErrGrantDenied, ErrGrantUnreadable).
	WaitingCoordination
	// LowRevision: the promise is above the floor, or at a counter floor, but its
	// registry revision is below that of the stored promise. It is refused for
	// good; only another attempt may do better. Result carries the floor.
	LowRevision
)

var outcomeNames = map[Outcome]string{Accepted: "ACCEPTED", Duplicate: "DUPLICATE", Superseded: "SUPERSEDED", Conflict: "CONFLICT",
	NeedsOperator: "NEEDS_OPERATOR", WaitingCoordination: "WAITING(coordination)", LowRevision: "REFUSED(registry-revision)"}

func (o Outcome) String() string {
	if s, ok := outcomeNames[o]; ok {
		return s
	}
	return "UNKNOWN"
}

// Result is one promise answer. Epoch and Term are the refusing floor's
// effective counters (Superseded, LowRevision); Existing is the stored promise (Conflict).
type Result struct {
	Outcome     Outcome
	Epoch, Term uint64
	Existing    []byte
}

// decision is the P2 verdict for one volume.
type decision struct {
	l       Lineage
	outcome Outcome // Accepted, Duplicate, Superseded, Conflict, NeedsOperator, LowRevision
	grant   bool    // equal to a counter floor: needs a fresh grant match
	floor   Floor
}

// Promise applies a candidate promise to every volume of its predecessor
// authority pred, which the caller resolved from retained HFSNOBJ bytes (or a
// verified supplied object). If any volume refuses, nothing is written. On
// Accepted every needed file and its directory are synced. grants is used
// only for the counter-floor row; nil means etcd is unreachable. The grant
// reads run without the store lock; the floors are then decided again, so a
// floor raised meanwhile is honoured.
//
// When ctx ends before the floors were decided, Promise returns its error and
// has promised nothing. Later it no longer matters: the write then runs to its
// end (writeEntry).
func (s *Store) Promise(ctx context.Context, pred record.NormalAuthority, p record.TransitionPromise, grants GrantReader) (Result, error) {
	var allocs map[fsapi.UUID]*coord.Allocation
	for {
		if err := ctxlock.Lock(ctx, &s.mu); err != nil { // another write can hang at the disk
			return Result{}, fmt.Errorf("promise: nothing was decided: %w", err)
		}
		if err := ctx.Err(); err != nil { // the caller gave up
			s.mu.Unlock()
			return Result{}, fmt.Errorf("promise: nothing was decided: %w", err)
		}
		r, done, needGrants, err := s.promiseLocked(ctx, pred, p, allocs)
		s.mu.Unlock()
		if done || err != nil {
			return r, err
		}
		if !needGrants || allocs != nil {
			return Result{}, fmt.Errorf("%w: grant reads did not settle", ErrInvalid) // unreachable
		}
		if grants == nil {
			return Result{Outcome: WaitingCoordination}, nil
		}
		if allocs, err = readGrants(ctx, pred, grants); err != nil {
			return Result{}, err
		}
		if allocs == nil {
			return Result{Outcome: WaitingCoordination}, nil
		}
	}
}

// promiseLocked decides every volume against the current floors and, when no
// grant read is missing, persists. done reports a final answer; needGrants
// asks the caller to read the grants without the lock and call again.
func (s *Store) promiseLocked(ctx context.Context, pred record.NormalAuthority, p record.TransitionPromise, allocs map[fsapi.UUID]*coord.Allocation) (Result, bool, bool, error) {
	if err := s.usable(); err != nil {
		return Result{}, true, false, err
	}
	body, err := s.admit(pred, p)
	if err != nil {
		return Result{}, true, false, err
	}
	decisions := make([]decision, 0, len(pred.Volumes))
	for _, nv := range pred.Volumes {
		l := Lineage{pred.Cluster, pred.RecoveryGeneration, nv.Volume}
		// P1d: a retired volume takes no promise, startup floor or not.
		if st := s.volumes[l]; st != nil && st.quarantined == nil && st.retired != nil {
			return Result{}, true, false, st.retired.refusal()
		}
		v, err := s.ready(l)
		if err != nil {
			return Result{}, true, false, err
		}
		decisions = append(decisions, decide(l, v.floor, p, body))
	}
	if r, refused := combine(decisions); refused {
		return r, true, false, nil
	}
	if needsGrant(decisions) {
		if allocs == nil {
			return Result{}, false, true, nil
		}
		if r, ok := matchGrants(pred, p, decisions, allocs); !ok {
			return r, true, false, nil
		}
	}
	r, err := s.persist(ctx, decisions, p, body)
	return r, true, false, err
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
	low := f.Promise != nil && p.RegistryRevision < f.Promise.RegistryRevision
	switch {
	case samePromise(f, body) && f.promiseAtTop():
		d.outcome = Duplicate
	case ef == math.MaxUint64 || tf == math.MaxUint64:
		d.outcome = NeedsOperator
	case p.Epoch > ef && p.Term > tf && low:
		d.outcome = LowRevision
	case p.Epoch > ef && p.Term > tf:
		d.outcome = Accepted
	case p.Epoch == ef && p.Term == tf && f.promiseAtTop():
		d.outcome = Conflict
	case p.Epoch == ef && p.Term == tf && low: // the counter floor may be the attempt's own grant
		d.outcome = LowRevision
	case p.Epoch == ef && p.Term == tf:
		d.outcome, d.grant = Accepted, true
	default:
		d.outcome = Superseded
	}
	return d
}

// combine returns the strongest refusal, if any volume refuses. A floor that
// explains the refusal comes before a registry revision, whatever the order of the volumes.
func combine(ds []decision) (Result, bool) {
	var worst *decision
	rank := map[Outcome]int{Conflict: 4, NeedsOperator: 3, Superseded: 2, LowRevision: 1}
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

func needsGrant(ds []decision) bool {
	for _, d := range ds {
		if d.grant {
			return true
		}
	}
	return false
}

// readGrants reads a fresh grant for every volume of pred, without any store
// lock. A volume without an allocation maps to nil. No map and no error means
// that etcd is unreachable.
func readGrants(ctx context.Context, pred record.NormalAuthority, grants GrantReader) (map[fsapi.UUID]*coord.Allocation, error) {
	out := make(map[fsapi.UUID]*coord.Allocation, len(pred.Volumes))
	for _, nv := range pred.Volumes {
		a, err := grants.GetGrant(ctx, nv.Volume)
		switch {
		case errors.Is(err, coord.ErrNotFound):
			out[nv.Volume] = nil
		case err != nil:
			return nil, grantError(nv.Volume, err)
		default:
			out[nv.Volume] = &a
		}
	}
	return out, nil
}

// grantError names a failed grant read that needs a person. It is nil if the
// read may succeed by itself later: etcd cannot be reached, or the caller gave up.
func grantError(v fsapi.UUID, err error) error {
	refused := coord.RefusedTLS("")
	switch {
	case err == nil || errors.Is(err, coord.ErrNotFound):
		return nil
	case errors.Is(err, coord.ErrDenied) || errors.As(err, &refused):
		return fmt.Errorf("%w: volume %v: %w", ErrGrantDenied, v, err)
	case errors.Is(err, coord.ErrUnavailable) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded):
		return nil
	}
	return fmt.Errorf("%w: volume %v: %w", ErrGrantUnreadable, v, err)
}

// matchGrants implements the counter-floor row: if any volume sits exactly
// at a counter floor, every volume of pred needs a fresh grant at exactly the
// promise counters, and each counter-floored volume's grant configuration
// must equal that counter file's. The refusal names the counter floor, which
// is at the promise's counters, and not another volume's lower one.
func matchGrants(pred record.NormalAuthority, p record.TransitionPromise, ds []decision, allocs map[fsapi.UUID]*coord.Allocation) (Result, bool) {
	for _, d := range ds {
		a := allocs[d.l.Volume]
		ok := a != nil
		if ok {
			h := a.Grant.History
			ok = a.Grant.Cluster == pred.Cluster && a.Grant.Volume == d.l.Volume && h.Generation == pred.RecoveryGeneration &&
				h.Epoch == p.Epoch && h.CoordinatorTerm == p.Term
			if ok && d.floor.Counter != nil && !d.floor.promiseAtTop() {
				ok = h.Configuration == d.floor.Counter.Configuration
			}
		}
		if !ok {
			return Result{Outcome: Superseded, Epoch: p.Epoch, Term: p.Term}, false
		}
	}
	return Result{}, true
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
		pc.Exclusions = append([]record.NormalRef(nil), p.Exclusions...)
		v.floor.Promise, v.floor.PromiseBytes = &pc, append([]byte(nil), body...)
		s.publish() // this volume's file and directory are synced
		wrote = true
	}
	if !wrote {
		return Result{Outcome: Duplicate}, nil
	}
	return Result{Outcome: Accepted}, nil
}
