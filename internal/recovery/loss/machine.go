package loss

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Hold is why a run stopped without finishing. A hold changes nothing
// further and the closure stays BLOCKED. HoldEmergencyActive is terminal for
// the attempt: it is written as a durable hold entry and New and Run refuse
// the transition from then on, so only a superseding plan and approval
// under a new transition continue the closure. Every other hold is
// retried by a later run (loss-resume) at the same step.
type Hold string

const (
	HoldNone              Hold = ""
	HoldEmergencyActive   Hold = "emergency-active"
	HoldRegistryRollback  Hold = "registry-rollback"
	HoldExclusionUnproven Hold = "exclusion-unproven"
	HoldEmergencyUnread   Hold = "emergency-unreadable" // the registry cannot be read: wait
)

// Result is one run's outcome. Reached is the highest completed step; At is
// the step a hold stopped before or in (L0 when nothing was held).
type Result struct {
	Reached     Step
	Hold        Hold
	At          Step
	Serving     bool
	Reservation *Reservation
	transition  record.UUID
}

// Machine is one accept-loss attempt: one plan, one approval, one
// transition. Each step persists intent before acting and verified
// completion after it; a new Machine over the same store resumes the same
// transition and never repeats a completed step.
//
// A rollback (Plan.Rollback) differs in two points: L4 stores no promise, as a
// new store of another generation cannot hold one about the old, and L7 begins
// with the retirement at the old directories.
type Machine struct {
	plan      Plan
	planBytes []byte
	approval  []byte
	digest    [32]byte
	store     Store
	fx        Effects
	reached   Step
	facts     Facts
	ended     bool // an emergency-active hold entry is durable
}

// New loads (or starts) the attempt. Every stored entry of the transition
// must bind the same plan digest: a resume never enlarges or changes an
// attempt. The lineage's predecessor authorities must be the plan's.
func New(ctx context.Context, plan, approval []byte, store Store, fx Effects) (*Machine, error) {
	p, err := DecodePlan(plan)
	if err != nil {
		return nil, errors.Join(ErrRefused, err)
	}
	m := &Machine{plan: p, planBytes: plan, approval: approval, digest: admin.LossDigest(plan), store: store, fx: fx}
	if err := m.checkLineage(); err != nil {
		return nil, err
	}
	if p.Rollback() && fx.Retirer == nil {
		return nil, fmt.Errorf("%w: a rollback without anybody who retires the old promises", ErrRefused)
	}
	entries, err := store.Load(ctx, p.Transition)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if e.Plan != m.digest {
			return nil, fmt.Errorf("%w: transition %s runs another plan", ErrRefused, p.Transition)
		}
		if e.Hold == HoldEmergencyActive {
			return nil, errEnded(p.Transition)
		}
		if e.Complete && e.Step >= m.reached {
			m.reached, m.facts = e.Step, e.Facts
		}
	}
	return m, nil
}

func (m *Machine) checkLineage() error {
	var hashes []record.Hash
	for _, a := range m.fx.Lineage.Predecessors() {
		h, err := record.NormalAuthorityHash(a)
		if err != nil {
			return err
		}
		hashes = append(hashes, h)
	}
	slices.SortFunc(hashes, func(a, b record.Hash) int { return slices.Compare(a[:], b[:]) })
	want := slices.Clone(m.plan.Predecessors)
	slices.SortFunc(want, func(a, b record.Hash) int { return slices.Compare(a[:], b[:]) })
	if !slices.Equal(hashes, want) {
		return fmt.Errorf("%w: predecessor authorities differ from the plan", ErrRefused)
	}
	return nil
}

// Reached is the highest completed step.
func (m *Machine) Reached() Step { return m.reached }

func errEnded(t record.UUID) error {
	return fmt.Errorf("%w: transition %s ended with an emergency-active hold; supersede it with a new plan", ErrRefused, t)
}

// Run drives the attempt as far as it can. A refusal returns ErrRefused and
// changes nothing; a hold returns a Result with Hold set.
func (m *Machine) Run(ctx context.Context) (Result, error) {
	if m.ended {
		return m.result(HoldNone, L0Planned), errEnded(m.plan.Transition)
	}
	if m.reached < L1Approved {
		if err := m.approve(ctx); err != nil {
			return m.result(HoldNone, L1Approved), err
		}
	} else if err := m.reapprove(); err != nil {
		return m.result(HoldNone, L0Planned), err
	}
	for step := m.reached + 1; step <= L7Installed; step++ {
		if step >= L3Preserved {
			if hold, err := m.emergencyRecheck(ctx); hold != HoldNone || err != nil {
				return m.result(hold, step), errors.Join(err, m.endOn(ctx, hold, step))
			}
		}
		if err := m.write(ctx, step, false); err != nil {
			return m.result(HoldNone, step), err
		}
		facts, hold, err := m.do(ctx, step)
		if hold != HoldNone || err != nil {
			return m.result(hold, step), err
		}
		if err := m.write(ctx, step, true, facts); err != nil {
			return m.result(HoldNone, step), err
		}
	}
	return m.result(HoldNone, L0Planned), nil
}

// Transition is the attempt's transition.
func (r Result) Transition() record.UUID { return r.transition }

func (m *Machine) result(h Hold, at Step) Result {
	r := Result{Reached: m.reached, Serving: m.reached == L7Installed, Reservation: m.facts.Reservation, transition: m.plan.Transition}
	if h != HoldNone {
		r.Hold, r.At = h, at
	}
	return r
}

// write appends an intent, or a completion with its facts; a completion
// advances the in-memory state only once it is durable.
func (m *Machine) write(ctx context.Context, step Step, complete bool, facts ...Facts) error {
	e := Entry{Transition: m.plan.Transition, Plan: m.digest, Step: step, Complete: complete}
	if complete {
		e.Facts = facts[0]
	}
	err := m.store.Append(ctx, e)
	if complete && (err == nil || errors.Is(err, ErrCrash)) { // ErrCrash: durable, then died
		m.reached, m.facts = step, e.Facts
	}
	return err
}

// endOn persists an emergency-active hold as the attempt's terminal entry.
func (m *Machine) endOn(ctx context.Context, hold Hold, step Step) error {
	if hold != HoldEmergencyActive {
		return nil
	}
	err := m.store.Append(ctx, Entry{Transition: m.plan.Transition, Plan: m.digest, Step: step, Hold: hold})
	if err == nil || errors.Is(err, ErrCrash) {
		m.ended = true
	}
	return err
}

// reapprove re-verifies the token on every run after L1: it must be the very
// token L1 verified against these plan bytes and persisted (New already
// bound every entry to this plan digest). The evidence digest and the
// registry and policy revisions are checked at L1 only, because L2 itself
// moves them; the emergency state is rechecked before each of L3..L7.
func (m *Machine) reapprove() error {
	if admin.LossDigest(m.approval) != m.facts.Approval {
		return fmt.Errorf("%w: approval is not the one the attempt persisted at L1", ErrRefused)
	}
	return nil
}

// approve is L1: verify the token against the exact plan bytes, the current
// evidence digest, the expected registry and policy revisions and the
// observed emergency state; only then persist it. Any mismatch refuses with
// no durable change.
func (m *Machine) approve(ctx context.Context) error {
	if _, err := verifyApproval(m.planBytes, m.approval, m.plan); err != nil {
		return err
	}
	ev, err := m.fx.Evidence(ctx)
	if err != nil || ev != m.plan.Evidence {
		return fmt.Errorf("%w: evidence changed since the plan", ErrRefused)
	}
	rev, err := m.fx.Registry.Revisions(ctx, m.plan.Closure)
	if err != nil || rev.Registry != m.plan.RegistryRevision || rev.Policy != m.plan.PolicyRevision {
		return fmt.Errorf("%w: registry revision changed since the plan", ErrRefused)
	}
	em, err := m.fx.Emergency.Observe(ctx, m.plan.Closure)
	if err != nil || em.Member || em.Revision != m.plan.EmergencyRevision {
		return fmt.Errorf("%w: emergency state changed since the plan", ErrRefused)
	}
	if err := m.write(ctx, L1Approved, false); err != nil {
		return err
	}
	return m.write(ctx, L1Approved, true, Facts{Approval: admin.LossDigest(m.approval)})
}

// emergencyRecheck runs before each of L3..L7 (and so right after L2's
// transaction). An unreadable registry waits; an emergency intent,
// activation or exit for a member holds the closure at this step with the
// reservation and loss_hold kept. An exit clears Member but moves the
// emergency revision, so a revision other than the plan's (L1 required
// equality and L2 does not move the emergency registry) also holds: an
// emergency that started and ended between two rechecks is still seen.
func (m *Machine) emergencyRecheck(ctx context.Context) (Hold, error) {
	em, err := m.fx.Emergency.Observe(ctx, m.plan.Closure)
	switch {
	case err != nil:
		return HoldEmergencyUnread, nil
	case em.Member, em.Revision != m.plan.EmergencyRevision:
		return HoldEmergencyActive, nil
	}
	return HoldNone, nil
}

// do performs one step from L2 and returns the facts it verified.
func (m *Machine) do(ctx context.Context, step Step) (Facts, Hold, error) {
	f := m.facts
	var hold Hold
	var err error
	switch step {
	case L2Reserved:
		hold, err = m.reserve(ctx, &f)
	case L3Preserved:
		err = m.preserve(ctx, &f)
	case L4Fenced:
		hold, err = m.fence(ctx, &f)
	case L5Materialized:
		err = m.materialize(ctx, &f)
	case L6Recorded:
		err = m.recordLoss(ctx, &f)
	case L7Installed:
		err = m.install(ctx)
	}
	return f, hold, err
}
