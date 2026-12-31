package registry

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/coord"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

// PolicyReader reads the coordination Policy once, as the D9
// PolicyObservation: revisions, digest, read source, mode and every
// loss_hold. An error means coordination is unreadable and no plan can be
// previewed or applied.
type PolicyReader interface {
	ObservePolicy(ctx context.Context) (em.PolicyObservation, error)
}

// HoldReader lists every loss_hold{closure, transition} the coordination
// policy holds. internal/coord stores the hold of a rollback
// (Policy.LossHold), and none of accept-loss yet (W2), so the holds come
// through this interface. No adapter exists yet:
// recovery/loss.MemRegistry answers only per closure (Hold), and the tests
// supply the list directly.
type HoldReader interface {
	LossHolds(ctx context.Context) ([]em.LossHold, error)
}

// CoordPolicy observes the policy through coord's read-only client
// interface. It never writes coordination: the emergency policy mirror is
// installed by the apply workflow after INTENT (D9, G5). Without a
// HoldReader it fails closed, since an absent hold list is not proof that
// no loss step is running.
type CoordPolicy struct {
	Reader coord.Reader
	Holds  HoldReader
}

// ObservePolicy implements PolicyReader with a linearizable GetPolicy. The
// digest is SHA-256 of the policy's JSON form, because coord exposes no
// stored canonical bytes yet (gap until W2 adds them).
func (c CoordPolicy) ObservePolicy(ctx context.Context) (em.PolicyObservation, error) {
	if c.Reader == nil || c.Holds == nil {
		return em.PolicyObservation{}, errors.New("registry: coordination reader or loss_hold source missing")
	}
	snap, err := c.Reader.GetPolicy(ctx)
	if err != nil {
		return em.PolicyObservation{}, err
	}
	var mode uint8
	switch snap.Policy.Mode {
	case coord.Normal:
		mode = em.PolicyModeNormal
	case coord.Emergency:
		mode = em.PolicyModeEmergency
	default:
		return em.PolicyObservation{}, fmt.Errorf("registry: policy mode %q", snap.Policy.Mode)
	}
	raw, err := json.Marshal(snap.Policy)
	if err != nil {
		return em.PolicyObservation{}, err
	}
	holds, err := c.Holds.LossHolds(ctx)
	if err != nil {
		return em.PolicyObservation{}, err
	}
	if snap.Revision <= 0 {
		return em.PolicyObservation{}, fmt.Errorf("registry: policy revision %d", snap.Revision)
	}
	return em.PolicyObservation{RegistryRevision: uint64(snap.Revision), ModificationRevision: uint64(snap.Revision),
		PolicySHA256: sha256.Sum256(raw), Source: em.ObservationLinearizable, Mode: mode, LossHolds: holds}, nil
}

func (r *Registry) observe(ctx context.Context) (em.PolicyObservation, error) {
	if r.cfg.Policy == nil {
		return em.PolicyObservation{}, fmt.Errorf("%w: no policy reader", ErrCoordination)
	}
	o, err := r.cfg.Policy.ObservePolicy(ctx)
	if err != nil {
		return em.PolicyObservation{}, fmt.Errorf("%w: %w", ErrCoordination, err)
	}
	return o, nil
}

// checkCoordination is the emergency-side loss_hold check (Takeover
// l.1766-1768, D9) and the G5 mode rule, against one fresh read:
//   - no loss_hold on a scope closure or on the closure of an unavailable
//     volume (unknown counts as held), for every action;
//   - actions 1 and 2 need a normal policy; actions 3-5 need the emergency
//     mirror when the read is linearizable (a local read cannot prove
//     either mode); actions 6 and 7 accept either mode;
//   - a source-2 read needs the acknowledgement and the clean survey;
//   - a 2.1 plan observed by a linearizable read applies only while the
//     policy's modification revision and digest are unchanged.
func (r *Registry) checkCoordination(ctx context.Context, plan em.Plan, closures map[em.UUID]em.UUID, ack, survey bool) error {
	o, err := r.observe(ctx)
	if err != nil {
		return err
	}
	if err := em.PreviewObservation(o, plan.Action, plan.Scope, closures, ack, survey); err != nil {
		return fmt.Errorf("%w: %w", ErrLossHold, err)
	}
	switch plan.Action {
	case em.ActionAdmit, em.ActionRevoke, em.ActionExit:
		if o.Source == em.ObservationLinearizable && o.Mode != em.PolicyModeEmergency {
			return fmt.Errorf("%w: action %d without the emergency policy mirror", ErrLossHold, plan.Action)
		}
	}
	if r.cfg.Minor == em.Minor21 && plan.Observed.Source == em.ObservationLinearizable &&
		(o.Source != em.ObservationLinearizable || o.ModificationRevision != plan.Observed.ModificationRevision ||
			o.PolicySHA256 != plan.Observed.PolicySHA256) {
		return fmt.Errorf("%w: policy changed since the plan observed it", ErrLossHold)
	}
	return nil
}

// checkMirror gates INTENT -> EXCLUDING (D9 source 1, kept by G5): a
// linearizable read must show an emergency-mode policy and no loss_hold on
// a scope closure. A 2.1 plan observed linearizably needs a linearizable
// read whose modification revision is above the observed one, so a stale
// emergency policy (a superseded attempt's) does not count as this
// generation's mirror CAS. A 2.0 plan has no observation to compare.
func (r *Registry) checkMirror(ctx context.Context, res *resolver) error {
	plan, err := res.plan(ctx, *r.cur.control.Plan, r.cfg.Minor)
	if err != nil {
		return err
	}
	o, err := r.observe(ctx)
	if err != nil {
		return err
	}
	for _, h := range o.LossHolds {
		for _, k := range plan.Scope.Closures {
			if h.Closure == k.Closure {
				return fmt.Errorf("%w: loss_hold on scope closure", ErrLossHold)
			}
		}
	}
	if o.Source == em.ObservationLinearizable && o.Mode != em.PolicyModeEmergency {
		return fmt.Errorf("%w: emergency policy mirror not installed", ErrLossHold)
	}
	if plan.Observed.Source != em.ObservationLinearizable {
		return nil
	}
	if o.Source != em.ObservationLinearizable {
		return fmt.Errorf("%w: linearizable plan needs a linearizable mirror read", ErrLossHold)
	}
	if o.ModificationRevision <= plan.Observed.ModificationRevision {
		return fmt.Errorf("%w: no mirror CAS after the plan's observed revision", ErrLossHold)
	}
	return nil
}

// Preview checks a candidate plan against the current record and a fresh
// coordination read without writing anything: the plan must name the
// current record as its expected control and pass checkCoordination.
func (r *Registry) Preview(ctx context.Context, planObject []byte, closures map[em.UUID]em.UUID, ack, survey bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.ready(); err != nil {
		return err
	}
	plan, err := em.DecodePlanObject(planObject, r.cfg.Minor)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrPlanBinding, err)
	}
	if plan.ExpectedControl != r.cur.ref || plan.Cluster != r.cfg.Cluster || plan.Run != r.cfg.Run {
		return fmt.Errorf("%w: plan does not extend the current record", ErrConflict)
	}
	return r.checkCoordination(ctx, plan, closures, ack, survey)
}
