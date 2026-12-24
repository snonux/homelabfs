package fencebroker

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// loadState returns the operation's state, writing StepAccepted with the
// current clock as its start when the state record never landed. checkStore has
// refused a state that was there and is lost.
func (b *Broker) loadState(d record.Hash) (opState, error) {
	st, err := readState(b.cfg.Store, d)
	if !errors.Is(err, ErrNotFound) {
		return st, err
	}
	st = opState{Request: d, Step: StepAccepted, Started: wireTime(b.cfg.Clock.Now())}
	return st, b.putState(st)
}

func (b *Broker) putState(st opState) error {
	raw, err := encodeState(st)
	if err != nil {
		return err
	}
	return b.cfg.Store.Put(statePath(st.Request), raw)
}

// resume drives one operation from its durable step to COMPLETED or
// UNKNOWN. Every step is written before its effect is relied on, so a
// restart at any point resumes the same operation.
func (b *Broker) resume(ctx context.Context, raw []byte, d record.Hash, req codec.Request, pt PlanTarget) (Result, error) {
	target, _ := b.enrolled(req.Target.VM)
	st, err := b.loadState(d)
	for err == nil {
		switch st.Step {
		case StepAccepted:
			if err = b.allowed(ctx, req, pt, st); err == nil {
				st, err = b.guard(req, st)
			}
		case StepGuarded, StepStopping:
			st, err = b.stop(ctx, req, target, pt, st)
		case StepObserved:
			st, err = b.sign(raw, req, st)
		case StepCompleted:
			return b.completed(st)
		case StepUnknown:
			return Result{Outcome: Unknown, Request: d, Reason: st.Reason}, nil
		default:
			err = fmt.Errorf("%w: step %d", ErrCorrupt, st.Step)
		}
	}
	return Result{}, err
}

// allowed looks again before the tombstone of a request whose record is there but
// of which nothing was done yet: the broker may have been killed then, any time ago.
// A refusal leaves the operation open, and its clock runs. After the total budget
// nothing is asked, because stop ends it UNKNOWN without a signal: so it always ends.
func (b *Broker) allowed(ctx context.Context, req codec.Request, pt PlanTarget, st opState) error {
	if !b.cfg.Clock.Now().Before(goTime(st.Started).Add(TotalBudget)) {
		return nil
	}
	_, refusal, err := b.lookAgain(ctx, req, pt, st)
	return errors.Join(refusal, err)
}

// lookAgain is a look inside an operation. It audits a refusal. The end of the
// context says nothing about the inventory: it is an error and no refusal.
func (b *Broker) lookAgain(ctx context.Context, req codec.Request, pt PlanTarget, st opState) (evidence string, refusal, err error) {
	evidence, refusal = b.look(ctx, req, pt)
	if refusal == nil {
		return evidence, nil, nil
	}
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	return "", refusal, b.audit(EventRefused, st.Request, req.Target.VM, st.Attempts, refusal.Error())
}

// guard makes the tombstone revoking the target launch durable before any
// stop can be signalled. A VM without one was never guarded: checkStore has
// refused a lost one. A launch already revoked (a crash after the write,
// or an earlier UNKNOWN operation) is not written again.
func (b *Broker) guard(req codec.Request, st opState) (opState, error) {
	vm, launch := req.Target.VM, req.Target.Launch
	t, _, ok, err := readTombstone(b.cfg.Store, vm)
	if err != nil {
		return st, err
	}
	if !ok {
		t = tombstone{Guard: guardID(vm), VM: vm}
	}
	if !t.revokes(launch) {
		t.Revision++
		t.Revoked = append(t.Revoked, revocation{Launch: launch, Request: st.Request})
		if t.Recovery != nil && t.revokes(t.Recovery.Launch) {
			t.Recovery = nil
		}
		raw, err := encodeTombstone(t)
		if err != nil {
			return st, err
		}
		if err := b.cfg.Store.Put(guardPath(vm), raw); err != nil {
			return st, err
		}
	}
	st.Step, st.GuardRevision = StepGuarded, t.Revision
	if err := b.putState(st); err != nil {
		return st, err
	}
	return st, b.audit(EventGuarded, st.Request, vm, 0, "")
}

// checkGuard proves the tombstone of the operation is still the durable
// current guard revoking the launch. Anything else is a manual incident.
func (b *Broker) checkGuard(req codec.Request, st opState) ([]byte, error) {
	t, raw, ok, err := readTombstone(b.cfg.Store, req.Target.VM)
	switch {
	case err == nil && !ok:
		err = fmt.Errorf("%w: tombstone of VM %v is missing", ErrIncident, req.Target.VM)
	case errors.Is(err, ErrIncident):
	case err != nil:
		return nil, err
	case t.Revision != st.GuardRevision || !t.revokes(req.Target.Launch):
		err = fmt.Errorf("%w: tombstone revision %d, operation holds %d", ErrIncident, t.Revision, st.GuardRevision)
	default:
		return raw, nil
	}
	return nil, errors.Join(err, b.audit(EventIncident, st.Request, req.Target.VM, st.Attempts, err.Error()))
}

func (b *Broker) call(req codec.Request, t codec.EnrolledTarget, st opState, deadline time.Time) Call {
	return Call{Target: t, Launch: req.Target.Launch, Request: st.Request, Attempt: int(st.Attempts),
		Deadline: minTime(b.cfg.Clock.Now().Add(RPCBudget), deadline)}
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// stop signals at most Attempts graceful stops and observes the launch
// until positive completion or the total budget, both on the injected
// clock and counted from the durable start. Timeout is UNKNOWN, never an
// escalation. After a restart the next observation comes first, and a
// further stop is sent only while attempts remain. Directly before each signal the
// inventory and the Authorizer are asked again. If they refuse the first one, the
// operation stays as it is; if a later one, no more is sent, and what the earlier
// did is still observed.
func (b *Broker) stop(ctx context.Context, req codec.Request, t codec.EnrolledTarget, pt PlanTarget, st opState) (opState, error) {
	deadline := goTime(st.Started).Add(TotalBudget)
	needSignal := true
	for {
		if _, err := b.checkGuard(req, st); err != nil {
			return st, err
		}
		if !b.cfg.Clock.Now().Before(deadline) {
			return b.unknown(req, st, "no positive completion within the 120 s budget")
		}
		if st.Attempts > 0 {
			if obs, ok := b.observe(ctx, req, t, st, deadline); ok {
				return b.observed(st, obs)
			}
		}
		now := b.cfg.Clock.Now()
		if !now.Before(deadline) {
			continue
		}
		if needSignal && st.Attempts < Attempts {
			var err error
			if st, needSignal, err = b.signal(ctx, req, t, pt, st, deadline); err != nil {
				return st, err
			}
			continue
		}
		if err := b.cfg.Clock.Sleep(ctx, min(PollInterval, deadline.Sub(now))); err != nil {
			return st, err
		}
	}
}

// signal looks whether the guest may be stopped, counts and records one stop attempt
// with the documents that allow it, and sends it. A failed, lost or late reply asks
// for another attempt.
func (b *Broker) signal(ctx context.Context, req codec.Request, t codec.EnrolledTarget, pt PlanTarget, st opState, deadline time.Time) (opState, bool, error) {
	evidence, refusal, err := b.lookAgain(ctx, req, pt, st)
	if err != nil || refusal != nil && st.Attempts == 0 {
		return st, false, errors.Join(refusal, err)
	}
	if refusal != nil {
		return st, false, nil
	}
	if !b.cfg.Clock.Now().Before(deadline) {
		return st, true, nil // the look took the rest of the budget
	}
	st.Step, st.Attempts = StepStopping, st.Attempts+1
	if err := b.putState(st); err != nil {
		return st, true, err
	}
	if err := b.audit(EventStopSignalled, st.Request, req.Target.VM, st.Attempts, evidence); err != nil {
		return st, true, err
	}
	c := b.call(req, t, st, deadline)
	err = b.cfg.Executor.Stop(ctx, c)
	if err == nil && b.cfg.Clock.Now().After(c.Deadline) {
		err = errors.New("reply after the RPC bound")
	}
	if err != nil {
		return st, true, b.audit(EventStopFailed, st.Request, req.Target.VM, st.Attempts, err.Error())
	}
	return st, false, nil
}

// observe reports positive completion only for a timely observation of
// the exact launch on the pinned host boot with supervisor continuity.
func (b *Broker) observe(ctx context.Context, req codec.Request, t codec.EnrolledTarget, st opState, deadline time.Time) (Observation, bool) {
	c := b.call(req, t, st, deadline)
	o, err := b.cfg.Executor.Observe(ctx, c)
	if err != nil || b.cfg.Clock.Now().After(c.Deadline) {
		return Observation{}, false
	}
	ok := o.Launch == req.Target.Launch && o.Exited && o.NoDomain && o.NoReplacement && o.Continuous &&
		o.HostBoot == b.cfg.HostBoot
	return o, ok
}

func (b *Broker) nextOrdinal() (uint64, error) {
	ops, err := readOperations(b.cfg.Store)
	if err != nil {
		return 0, err
	}
	n, err := readOrdinal(b.cfg.Store, ops)
	if err != nil {
		return 0, err
	}
	n++
	return n, b.cfg.Store.Put(ordinalPath, encodeOrdinal(n))
}

// observed allocates the action ordinal and records the observation, so a
// restart re-signs the same body.
func (b *Broker) observed(st opState, o Observation) (opState, error) {
	n, err := b.nextOrdinal()
	if err != nil {
		return st, err
	}
	st.Step, st.Ordinal, st.HostBoot, st.BrokerBoot = StepObserved, n, o.HostBoot, b.cfg.Boot
	st.Stopped, st.Observed = wireTime(o.Stopped), wireTime(b.cfg.Clock.Now())
	return st, b.putState(st)
}

// sign signs the attestation of a positive completion under the still
// current guard. Ed25519 is deterministic, so re-signing after a restart
// yields the same bytes.
func (b *Broker) sign(raw []byte, req codec.Request, st opState) (opState, error) {
	g, err := b.checkGuard(req, st)
	if err != nil {
		return st, err
	}
	body := codec.AttestationBody{
		Form: req.Form, Request: raw,
		Observation: codec.Observation{Exit: 1, NoDomain: 1, NoReplacement: 1},
		Guard:       codec.GuardBinding{Guard: guardID(req.Target.VM), Revision: st.GuardRevision, SHA256: sha256.Sum256(g)},
		HostBoot:    st.HostBoot, BrokerBoot: st.BrokerBoot, Ordinal: st.Ordinal,
		Requested: st.Started, Stopped: st.Stopped, Observed: st.Observed,
	}
	signed, err := codec.SignAttestation(body, b.cfg.Key)
	if err != nil {
		return st, err
	}
	ref := sha256.Sum256(signed)
	if err := b.cfg.Store.Put(attestPath(ref), signed); err != nil {
		return st, err
	}
	st.Step, st.Attestation = StepCompleted, ref
	if err := b.putState(st); err != nil {
		return st, err
	}
	return st, b.audit(EventCompleted, st.Request, req.Target.VM, st.Attempts, "")
}

func (b *Broker) unknown(req codec.Request, st opState, reason string) (opState, error) {
	st.Step, st.Reason = StepUnknown, reason
	if err := b.putState(st); err != nil {
		return st, err
	}
	return st, b.audit(EventUnknown, st.Request, req.Target.VM, st.Attempts, reason)
}

func (b *Broker) completed(st opState) (Result, error) {
	att, err := readAttestation(b.cfg.Store, st.Request, st.Attestation)
	if err != nil {
		return Result{}, err
	}
	return Result{Outcome: Completed, Request: st.Request, Attestation: att, Ref: st.Attestation, Ordinal: st.Ordinal}, nil
}
