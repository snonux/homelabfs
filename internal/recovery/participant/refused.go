package participant

// The refusals by name (T6 slice 6c, task ad5; docs/spec/Takeover/12-participant-messages.md,
// "Refusals"): from an error of the Door to the body of kind 51. Nothing sends one yet.

import (
	"context"
	"errors"
	"fmt"
	"syscall"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/promise"
)

// Refused is an ask that got no answer. The zero values tell the asker least.
type Refused struct {
	// Err is what the Door gave. It knows whether etcd named the asker as the controller of the
	// attempt; without that the asker is told that it is refused, and no more: to wait, unless
	// etcd itself said that there is nothing to wait for. No other error shows in it (C42).
	Err error
	// Waiting is how long the node has waited for the same thing. If it is zero, it is since when the Door has
	// told the attempt the same. What it says of the other request or install that it is at comes first.
	Waiting time.Duration
}

// Reply is the refusal for the asker, which the codec always takes for an ask that it took. ok is
// false for a request that no controller sends: then the session ends, and there is no reply.
func (r Refused) Reply(ask record.StepAsk) (body record.StepRefusal, ok bool) {
	body, ok = r.Named(ask)
	if _, shown := errors.AsType[*shownError](r.Err); !ok || shown {
		return body, ok
	}
	bare := record.StepRefusal{Ask: ask.Ask, Attempt: ask.Attempt, Step: ask.Step, Verdict: record.StepNotYet, Reason: record.StepNotShown}
	if _, looked := errors.AsType[*noRightError](r.Err); looked {
		bare.Verdict, bare.Reason = record.StepPerson, record.StepPersonRefused
	}
	return bare, true
}

// Named is the refusal with all that this node knows, for its own log and status. Nobody but the
// controller of the attempt may see it.
func (r Refused) Named(ask record.StepAsk) (body record.StepRefusal, ok bool) {
	body = record.StepRefusal{Ask: ask.Ask, Attempt: ask.Attempt, Step: ask.Step}
	if errors.Is(r.Err, ErrInvalid) {
		return record.StepRefusal{}, false
	}
	body.Verdict, body.Reason = named(r.Err)
	switch body.Verdict {
	case record.StepOtherLaunch:
		return body, true
	case record.StepNever:
		if why, _ := errors.AsType[*Refusal](r.Err); complete(why, ask) {
			body.Predecessor = why.Predecessor
			if why.Reason == ReasonRevision || why.Reason == ReasonExhausted {
				body.Epoch, body.Term = why.Epoch, why.Term
			}
			if why.Reason == ReasonRevision {
				body.Kept = why.Kept
			}
			return body, true
		}
		body.Verdict, body.Reason = record.StepPerson, record.StepPersonOther
	case record.StepBusy, record.StepNotYet:
		waiting := r.Waiting
		if shown, ok := errors.AsType[*shownError](r.Err); ok && waiting == 0 && !shown.since.IsZero() {
			waiting = time.Since(shown.since)
		}
		if at, ok := errors.AsType[*atError](r.Err); ok {
			waiting = time.Since(at.since)
		}
		body.Waiting = uint64(max(0, waiting.Milliseconds()))
	}
	if ahead, is := errors.AsType[*RevisionAhead](r.Err); is && body.Reason == record.StepPersonRevisionAhead && body.Verdict == record.StepPerson {
		body.Own = ahead.Own
	}
	body.Detail = record.StepDetail(r.Err)
	return body, true
}

// complete: the asker can act on it, and takes it (record.CheckStepReply).
func complete(why *Refusal, ask record.StepAsk) bool {
	if why.Reason.String() == "" || why.Reason == ReasonRevision && why.Kept == 0 {
		return false
	}
	for _, c := range ask.Closes {
		if c.Predecessor == why.Predecessor {
			return true
		}
	}
	return false
}

// named finds the verdict and reason of an error, which may have many names at once: what needs a
// person comes before what may pass, and what has no name needs a person.
func named(err error) (verdict uint8, reason uint16) {
	is := func(targets ...error) bool {
		for _, t := range targets {
			if errors.Is(err, t) {
				return true
			}
		}
		return false
	}
	person := func(reason uint16) (uint8, uint16) { return record.StepPerson, reason }
	ahead, _ := errors.AsType[*RevisionAhead](err)
	why, _ := errors.AsType[*Refusal](err)
	switch {
	case is(ErrEmergency):
		return person(record.StepPersonEmergency)
	case is(ErrNoSteps, ErrServed):
		return person(record.StepPersonOther)
	case is(ErrUncertain):
		return person(record.StepPersonUncertain)
	case is(ErrPromiseGone):
		return person(record.StepPersonPromiseGone)
	case is(ErrCorrupt, promise.ErrQuarantined):
		return person(record.StepPersonDamage)
	case is(ErrNewer):
		return person(record.StepPersonNewer)
	case is(ErrBlocked):
		return person(record.StepPersonDamage)
	case is(ErrFailed, promise.ErrFailed, fence.ErrFailed):
		return person(record.StepPersonStoreFailed)
	case is(ErrFull):
		return person(record.StepPersonStoreFull)
	case is(ErrOtherRequest):
		return person(record.StepPersonOtherRequest)
	case is(ErrUnknownPredecessor):
		return person(record.StepPersonPredecessor)
	case is(promise.ErrGrantDenied, errDenied):
		return person(record.StepPersonDenied)
	case is(promise.ErrGrantUnreadable, errUnread):
		return person(record.StepPersonUnreadable)
	case is(errNoAttempt):
		return person(record.StepPersonAttemptUnknown)
	case ahead != nil && ahead.Own != 0:
		return person(record.StepPersonRevisionAhead)
	case why != nil:
		return record.StepNever, uint16(why.Reason)
	case is(ErrOtherLaunch):
		return record.StepOtherLaunch, 0
	case is(ErrInstalling, ErrBusy):
		return record.StepBusy, 0
	case is(errNotStored) && is(syscall.ENOSPC, syscall.EDQUOT):
		return record.StepNotYet, record.StepWaitsRoom
	case is(ErrNotYet) && is(promise.ErrIncomplete):
		return record.StepNotYet, record.StepWaitsFloor
	case is(ErrNotYet):
		return record.StepNotYet, record.StepWaitsCoordination
	case is(context.DeadlineExceeded, context.Canceled):
		return record.StepNotYet, record.StepWaitsWork
	}
	return person(record.StepPersonOther)
}

// WayOut is what an operator has to be told with a refusal for a registry revision, or "". It is
// a list in the order in which it is done: a registry that was raised cannot be taken back, and a
// promise that a node keeps neither, so both come after the questions and after the guests (C44).
// It says first that the list cannot be done to its end today, and what is missing (C46).
func WayOut(r record.StepRefusal) string {
	const gap = "Today there is no safe way to raise the registry, so stop no guest for it. The questions below cannot all be asked either: no command and no status shows the revision that a node keeps, " +
		"only a refusal names it, for the node that refuses, and no command ends an attempt. " +
		"The daemon and its configuration are in a guest, and with all guests off nobody reaches them; a guest that is started by hand to get at them is a boot that the guard has not recorded, " +
		"and a later proof that a guest was stopped hangs on that record. Missing are the launch guard in use, a guarded start with the daemon held back, a command that raises etcd's policy, " +
		"and a settled place for etcd. The order, once they are there:\n"
	const last = "Raise the registry to that revision, in etcd's policy and in the configuration of every node. This cannot be taken back, and it restarts every daemon: " +
		"each launch that had rights under the old authority then needs its own exclusion. " +
		"If the revision is 18446744073709551615 this works only once, as the registry can never change again.\n"
	const stop = "Stop all guests, in order and under the guard. The volume is away from here on.\n"
	const end = "Start the guests under the guard, and then a COLD attempt.\n" +
		"Never edit or remove the promise file. See docs/spec/Takeover/12-participant-messages.md, The registry revision."
	switch verdict, reason, _ := r.Read(); {
	case verdict == record.StepNever && reason == record.StepNeverRevision:
		return fmt.Sprintf("This node keeps a promise with registry revision %d and refuses every lower one.\n", r.Kept) + gap +
			"1. Raise nothing yet. Read the kept revision at every node, and take the highest: with a lower one all guests stop once more.\n" +
			"2. " + stop + "3. " + last + "4. " + end
	case verdict == record.StepPerson && reason == record.StepPersonRevisionAhead:
		return fmt.Sprintf("The controller's promise is above the registry of this node, which has registry revision %d.\n", r.Own) + gap +
			"1. Raise nothing yet. Look at the promise and at the registry of the controller's node. If that registry is the same as here, or the promise is above it too, " +
			"the promise is wrong and this node is right: end the attempt, raise nothing, and look for the fault in the controller. " +
			"With a raised registry this node would keep the wrong promise for good. " +
			"The gates that the attempt stopped stay stopped, also at the healthy nodes, until another attempt installs a successor. " +
			"Do not restart the daemons for it: a restart opens nothing, and each launch then needs its own exclusion.\n" +
			"2. Only if this node is behind the controller's: read the kept revision at every node, and take the highest of them and of the controller's registry.\n" +
			"3. " + stop + "4. " + last + "5. " + end
	}
	return ""
}
