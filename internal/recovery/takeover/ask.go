package takeover

// The asks of D3 and D4, and of C1 and C2 (close.go). At D3 and D4 the two nodes of the pair stop what they do
// under the authority and keep what they have in RAM. The own node is asked as the other one is, without a session.

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

func keyOf(r transition.Request) transition.Key {
	return transition.Key{Attempt: r.Attempt, Code: r.Step.Code, Instance: *r.Instance}
}

func (a *Attempt) ask(ctx context.Context, r transition.Request) (transition.Outcome, error) {
	known := r.Step.Code == participant.StepGate || r.Step.Code == participant.StepPreserve || a.c.cfg.Close != nil && sendsPromise(r.Step.Code)
	if r.Instance == nil || !known {
		return transition.Outcome{}, fmt.Errorf("takeover: nobody is asked for %s", r.Step.ID)
	}
	if out, ok, err := a.noEmergency(ctx); !ok || err != nil {
		return out, err
	}
	if out, ok, err := a.unchanged(ctx); !ok || err != nil {
		return out, err
	}
	key := keyOf(r)
	if err := a.prepare(ctx, key); err != nil {
		return transition.Outcome{}, err
	}
	round, cancel := a.c.cfg.Clock.WithTimeout(ctx, askRound)
	defer cancel()
	n, err := a.c.asker.Ask(round, key)
	switch {
	case errors.Is(err, participant.ErrHandedOn):
		return a.otherLaunch(ctx, key)
	case errors.Is(err, participant.ErrRegistryBehind):
		return a.stop(ctx, participant.AskNeedsOperator, BlockKept)
	case errors.Is(err, participant.ErrAskerStopped): // may be a deadline too, but not that of the round
		return transition.Outcome{}, err
	case err != nil && ctx.Err() == nil && round.Err() != nil && errors.Is(err, round.Err()):
		return transition.Outcome{Hold: transition.Waiting, Reason: noAnswerOf + key.Instance.String()}, nil
	case err != nil:
		return transition.Outcome{}, err
	}
	return a.answered(ctx, key, n)
}

// prepare writes the request before it is sent the first time. A later try sends what is there.
func (a *Attempt) prepare(ctx context.Context, key transition.Key) error {
	asked, ok, err := a.c.asked(a.id)
	if err != nil || !ok {
		return errors.Join(err, fmt.Errorf("takeover: an ask without what D1 found (%t)", ok))
	}
	to := asked.Found.Pair[0]
	if to.Node != key.Instance {
		to = asked.Found.Pair[1]
	}
	closes := []participant.Close{{Predecessor: a.cmd.Authority}}
	if sendsPromise(key.Code) {
		if closes, err = a.c.cfg.Asks.Promises(a.id); err != nil {
			return err
		}
	}
	defer a.note()
	return a.c.cfg.Asks.Prepare(ctx, participant.Request{Cluster: a.c.cfg.Ask.Cluster, Key: key, To: to, Trigger: a.cmd.trigger(a.seen.authority),
		Closes: closes, Closure: a.seen.authority.Closure})
}

// answered is what the reply means. One that ended the attempt is in the log already.
func (a *Attempt) answered(ctx context.Context, key transition.Key, n participant.AskNote) (transition.Outcome, error) {
	switch n.Action {
	case participant.AskAnswered:
		if sendsPromise(key.Code) {
			if out, ok, err := a.notClosed(ctx, key, n.Response); !ok || err != nil {
				return out, err
			}
		}
		ev, err := answerEvidence(n.Response)
		return transition.Outcome{Evidence: ev}, err
	case participant.AskExclude:
		return a.otherLaunch(ctx, key)
	case participant.AskLeave:
		return a.stop(ctx, participant.AskNeedsOperator, "attempt-of-another-node")
	}
	s, err := a.stand()
	switch {
	case err != nil:
		return transition.Outcome{}, err
	case !s.Over:
		return transition.Outcome{}, fmt.Errorf("takeover: node %v ended the attempt, and the log does not have it", key.Instance)
	case s.Superseded:
		return transition.Outcome{Superseded: true}, nil
	}
	if s.Reason == "" {
		s.Reason = "refused-by:" + key.Instance.String()
	}
	return transition.Outcome{Hold: s.Hold, Reason: reasonText(s.Reason)}, nil
}

// otherLaunch: the pair is broken, as the launch that D1 found at this node is over.
func (a *Attempt) otherLaunch(ctx context.Context, key transition.Key) (transition.Outcome, error) {
	return a.stop(ctx, participant.AskNeedsOperator, "other-launch:"+key.Instance.String())
}

func answerEvidence(r participant.Response) ([]transition.Evidence, error) {
	frames, err := lastFrames(r.Answer)
	return append(frames, transition.Evidence{Class: transition.ClassAcknowledge, Digest: sha256.Sum256(r.Answer), Locator: append(append([]byte(nil), r.By.Node[:]...), r.By.Incarnation[:]...)}), err
}
