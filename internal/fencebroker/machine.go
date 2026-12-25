package fencebroker

import (
	"bytes"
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
			st, err = b.begin(ctx, req, pt, st)
		case StepGuarded, StepStopping:
			st, err = b.stop(ctx, req, target, pt, st)
		case StepObserved:
			st, err = b.sign(ctx, raw, req, pt, st)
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

// begin looks again before the tombstone of a request whose record is there but
// of which nothing was done yet: the broker may have been killed then, any time ago.
// A refusal leaves the operation open, and its clock runs. After the total budget
// nothing is asked and nothing revoked: the operation ends.
func (b *Broker) begin(ctx context.Context, req codec.Request, pt PlanTarget, st opState) (opState, error) {
	if !b.over(st) {
		if _, refusal, err := b.lookAgain(ctx, req, pt, st); refusal != nil || err != nil {
			return st, errors.Join(refusal, err)
		}
	}
	if b.over(st) { // the look may have taken the rest
		return b.end(req, st)
	}
	return b.guard(req, st)
}

// over reports whether the total budget of the operation has ended, or cannot be measured
// any more because the clock went back.
func (b *Broker) over(st opState) bool {
	return b.wentBack(st) || !b.cfg.Clock.Now().Before(goTime(st.Started).Add(TotalBudget))
}

// exitOver is over for a recorded exit whose proof is refused: its budget counts from the
// start of this broker process if that is later, so that a long restart of the host does not lose the
// proof. It only keeps the guest blocked for longer: nothing is sent after an exit. A
// broker start that is later than now was read from a wrong clock and does not count.
func (b *Broker) exitOver(st opState) bool {
	if b.wentBack(st) {
		return true
	}
	now, from := b.cfg.Clock.Now().Round(0), goTime(st.Started)
	if b.started.After(from) && !b.started.After(now) {
		from = b.started
	}
	return !now.Before(from.Add(TotalBudget))
}

// wentBack reports whether the clock shows less than the operation's start, or less than
// this process saw while it worked on the operation. Nobody knows then how much of the
// budget is left, so none is: once true it stays true. A broker that started
// again knows only the start.
func (b *Broker) wentBack(st opState) bool {
	now := b.cfg.Clock.Now().Round(0) // the wall clock, as in the start
	start := goTime(st.Started)
	back := now.Before(start) || now.Before(b.seen[st.Request])
	if back {
		now = start.Add(TotalBudget) // until then it is back, and from then on over
	}
	b.seen[st.Request] = now
	return back
}

// end ends an operation UNKNOWN whose budget is over and whose exit nobody saw. It
// revokes nothing: a launch without a revocation keeps none, and the state then holds
// revision 0. If the launch is revoked already, by a kill between tombstone and state or
// by an earlier request, the state holds that revision.
func (b *Broker) end(req codec.Request, st opState) (opState, error) {
	reason := "the 120 s budget ended"
	if b.wentBack(st) {
		reason = "the clock of the host went back"
	}
	if st.Step == StepAccepted {
		t, _, _, err := readTombstone(b.cfg.Store, req.Target.VM)
		if err != nil {
			return st, err
		}
		if !t.revokes(req.Target.Launch) {
			return b.unknown(req, st, reason+" before the launch was revoked")
		}
		if st, err = b.guard(req, st); err != nil { // writes no tombstone
			return st, err
		}
	}
	if _, err := b.checkGuard(req, st); err != nil {
		return st, err
	}
	return b.unknown(req, st, reason+" without a positive completion")
}

// lookAgain is a look inside an operation. It audits a refusal and marks it with ErrOpen. The end of the
// context says nothing about the inventory: it is an error and no refusal.
func (b *Broker) lookAgain(ctx context.Context, req codec.Request, pt PlanTarget, st opState) (evidence string, refusal, err error) {
	evidence, refusal = b.look(ctx, req, pt)
	if refusal == nil {
		return evidence, nil, nil
	}
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	return "", fmt.Errorf("%w: %w", ErrOpen, refusal), b.audit(EventRefused, st.Request, req.Target.VM, st.Attempts, refusal.Error())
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
	return nil, errors.Join(err, b.audit(b.eventOf(req.Target.VM, err), st.Request, req.Target.VM, st.Attempts, err.Error()))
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
		if b.over(st) {
			return b.end(req, st)
		}
		if st.Attempts > 0 {
			if obs, ok := b.observe(ctx, req, t, st, deadline); ok {
				return b.observed(st, obs)
			}
		}
		if b.over(st) {
			continue
		}
		if needSignal && st.Attempts < Attempts {
			var err error
			if st, needSignal, err = b.signal(ctx, req, t, pt, st, deadline); err != nil {
				return st, err
			}
			continue
		}
		if err := b.cfg.Clock.Sleep(ctx, min(PollInterval, deadline.Sub(b.cfg.Clock.Now()))); err != nil {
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
	if b.over(st) {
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
	if err != nil || b.cfg.Clock.Now().After(c.Deadline) || b.wentBack(st) {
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

// sign signs the attestation of a positive completion under the still current guard,
// after one more look: the proof closes every view of the request, so none of them may
// have been found elsewhere meanwhile. A refusal leaves the operation open until exitOver,
// for the exit may be recorded nowhere else any more, and then ends it UNKNOWN. Ed25519 is
// deterministic, so re-signing after a restart yields the same bytes. Bytes that are
// stored already followed a look that said yes, and nothing can take them back: the
// operation only completes then. Damaged ones end nothing.
func (b *Broker) sign(ctx context.Context, raw []byte, req codec.Request, pt PlanTarget, st opState) (opState, error) {
	signed, err := b.attest(raw, req, st)
	if err != nil {
		return st, err
	}
	ref, evidence := sha256.Sum256(signed), ""
	switch there, err := b.cfg.Store.Get(attestPath(ref)); {
	case errors.Is(err, ErrNotFound):
		var refusal error
		if evidence, refusal, err = b.lookAgain(ctx, req, pt, st); err != nil {
			return st, err
		}
		if refusal != nil {
			if !b.exitOver(st) {
				return st, fmt.Errorf("%w: %w", ErrStopped, refusal) // the same request or EndExpired asks again
			}
			return b.unknown(req, unobserved(st), "the guest ended, but the look before the proof refused")
		}
		if err := b.cfg.Store.Put(attestPath(ref), signed); err != nil {
			return st, err
		}
	case err != nil:
		return st, err
	case !bytes.Equal(there, signed):
		return st, damagedProof(attestPath(ref))
	}
	st.Step, st.Attestation = StepCompleted, ref
	if err := b.putState(st); err != nil {
		return st, err
	}
	delete(b.seen, st.Request)
	return st, b.audit(EventCompleted, st.Request, req.Target.VM, st.Attempts, evidence)
}

// unobserved drops the observation: UNKNOWN holds none. Its ordinal stays unused.
func unobserved(st opState) opState {
	return opState{Request: st.Request, Step: st.Step, Attempts: st.Attempts, Started: st.Started, GuardRevision: st.GuardRevision}
}

// attest returns the signed attestation of an observed operation.
func (b *Broker) attest(raw []byte, req codec.Request, st opState) ([]byte, error) {
	g, err := b.checkGuard(req, st)
	if err != nil {
		return nil, err
	}
	return codec.SignAttestation(attestationBody(raw, req, st, g), b.cfg.Key)
}

// attestationBody is what the proof of an observed operation says. g is the exact tombstone.
func attestationBody(raw []byte, req codec.Request, st opState, g []byte) codec.AttestationBody {
	return codec.AttestationBody{
		Form: req.Form, Request: raw,
		Observation: codec.Observation{Exit: 1, NoDomain: 1, NoReplacement: 1},
		Guard:       codec.GuardBinding{Guard: guardID(req.Target.VM), Revision: st.GuardRevision, SHA256: sha256.Sum256(g)},
		HostBoot:    st.HostBoot, BrokerBoot: st.BrokerBoot, Ordinal: st.Ordinal,
		Requested: st.Started, Stopped: st.Stopped, Observed: st.Observed,
	}
}

func (b *Broker) unknown(req codec.Request, st opState, reason string) (opState, error) {
	st.Step, st.Reason = StepUnknown, reason
	if err := b.putState(st); err != nil {
		return st, err
	}
	delete(b.seen, st.Request)
	return st, b.audit(EventUnknown, st.Request, req.Target.VM, st.Attempts, reason)
}

func (b *Broker) completed(st opState) (Result, error) {
	att, err := readAttestation(b.cfg.Store, st.Request, st.Attestation)
	if err != nil {
		return Result{}, err
	}
	return Result{Outcome: Completed, Request: st.Request, Attestation: att, Ref: st.Attestation, Ordinal: st.Ordinal}, nil
}
