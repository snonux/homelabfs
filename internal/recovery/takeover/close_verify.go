package takeover

// C4 (task ad5, T19; docs/spec/Takeover/18-building-the-controller.md, "T19, the close"): every launch
// that had anything under the old authority is closed in one of two ways, by its own answers or by an
// exclusion that covers all of it. How a launch is excluded is C3, which stands behind Exclusion.

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

const codeC4 uint16 = 36

// surveyNotBuilt is why an attempt ends behind C4, unless CloseConfig.Survey is there.
const surveyNotBuilt = "survey-not-built"

// openAfterC3 is the wait of C4 for a node. That of C3 is "close:", and a broker that answers ends it.
const openAfterC3 = "open-after-C3:"

// NewCommand is a wait of C3 for a node that no answer of a broker ends either: this attempt asks nobody any more.
const NewCommand = "new-command:"

// FloorUnknown is a wait of C3 for a node that does not say its floor now.
const FloorUnknown = "floor-unknown:"

// NoRecordedStop is what the look of C3 says of a node with a launch that only the records of the broker can close, and nobody here knows them.
const NoRecordedStop = "no-recorded-stop:"

// WaitsForApproval is a wait of C3 for a person who lets the broker stop a guest of the node.
const WaitsForApproval = "approval:"

// Exclusion is C3 and what it proves (internal/recovery/exclusion). Without one no attempt comes past C2, since nothing
// else shows that A is over.
type Exclusion struct {
	// Step is the action of C3. It is asked only right after everything was looked at again, as at D5.
	Step Excluder
	// Domains are the rights and views of every launch that ran under the authority, as the nodes of the pair and what
	// starts them tell. The logs know only who took part in a takeover: a C that was started again before the
	// first command is in none of them, and so is a later launch of A. What it cannot tell is an error, and C3 and C4 wait. They
	// wait too if a launch that this node knows is not among them, since then others can be missing.
	Domains func(context.Context, record.NormalAuthority, [2]record.Launch) ([]fence.Domain, error)
	// Proofs are what C3 got for the attempt of the case, each for a request whose bytes this attempt stored: the
	// answers of views, and attestations. A reply closes a view and nothing else: a right is closed by the C2 of
	// its launch or by an attestation, so C4 drops a reply that says a right is closed.
	Proofs func(context.Context, Case) ([]fence.Reply, []fence.Attestation, error)
	// Verifier looks at each attestation again. C4 takes none that it refuses.
	Verifier fence.Verifier
	// Look says why C3 could never come to its end with this pair, as an error of WaitFor. It asks no broker. NoRecordedStop counts
	// only before D2 (fences). Nil says nothing, and then no launch is held against the join records.
	Look func(ctx context.Context, a record.NormalAuthority, pair [2]record.Launch) error
	// Ended are the launches of the nodes of the pair that ended before the ones of the pair, in the same launch of their guest. The answer of
	// the later launch to C2 closes them too. Nil: none.
	Ended func(ctx context.Context, a record.NormalAuthority, pair [2]record.Launch) ([]record.Launch, error)
}

func (e *Exclusion) whole() bool {
	return e == nil || e.Step != nil && e.Domains != nil && e.Proofs != nil && e.Verifier != nil
}

// verifyClose is C4. It looks at everything again first, so that a node that was started again since
// D5 is found: its new launch has rights that nobody closed.
func (a *Attempt) verifyClose(ctx context.Context) (transition.Outcome, error) {
	if out, err := a.recheck(ctx); err != nil || out.Hold != transition.Running || out.Superseded {
		return out, err
	}
	st, err := a.closed(ctx, durable{a})
	if out, ended, err := a.endsFor(ctx, err); ended {
		return out, err
	}
	switch {
	case errors.Is(err, fence.ErrRediscover):
		return a.stop(ctx, participant.AskSuperseded, "refused-at-C3")
	case errors.Is(err, fence.ErrQuarantine):
		return a.stop(ctx, participant.AskQuarantined, "conflict-at-C3")
	}
	if err != nil {
		return transition.Outcome{}, err
	}
	if !st.Complete {
		l := st.Waiting[0].Launch // C3 is over for each node, so nobody asks for a proof of this one any more
		return transition.Outcome{}, WaitFor(openAfterC3+l.Node.String(), fmt.Errorf("takeover: launch %s of node %s is open, and this attempt asks for no other proof: "+
			"it can have begun after C3, or opened a view. A person gives a new command", l.Incarnation, l.Node))
	}
	return transition.Outcome{}, nil
}

// closed holds the inventory against the answers of C2 and what C3 brought.
func (a *Attempt) closed(ctx context.Context, log fence.CompletionLog) (fence.Status, error) {
	n, err := a.needs(ctx)
	if err != nil {
		return fence.Status{}, err
	}
	x := a.c.cfg.Close.Exclusion
	replies, proofs, err := x.Proofs(ctx, n.Case)
	if err != nil {
		return fence.Status{}, &passing{"discovery", err}
	}
	replies = slices.DeleteFunc(slices.Clone(replies), func(r fence.Reply) bool {
		return r.Answer == fence.AnswerClosed && r.Domain.Kind != fence.View
	})
	if replies, err = promised(replies, n.promises); err != nil {
		return fence.Status{}, err
	}
	c, err := fence.NewCloser(fence.CloserConfig{Promises: n.promises, Inventory: n.inventory, Log: log, Verifier: x.Verifier})
	if err != nil {
		return fence.Status{}, err
	}
	if err := feed(ctx, c, n.inventory, append(n.own, replies...), proofs); err != nil {
		return fence.Status{}, err
	}
	return c.Status(), nil
}

// promised are the replies without those that close something under other bytes than the promise of the
// attempt. Such a one is no answer, and it must not stand before an exclusion of its launch.
func promised(replies []fence.Reply, promises []record.TransitionPromise) (out []fence.Reply, err error) {
	for _, p := range promises {
		sent, bad := record.EncodeTransitionPromise(p)
		err = errors.Join(err, bad)
		for _, r := range replies {
			if r.Domain.Predecessor == p.PredecessorAuthority && (r.Answer != fence.AnswerClosed || bytes.Equal(r.Promise, sent)) {
				out = append(out, r)
			}
		}
	}
	return out, err
}

// feed gives the Closer what closes a launch as a whole. Half of the answers of a launch and an exclusion
// of its other half are no close: a launch that did not answer for all that it has needs an
// exclusion that covers all that it has.
func feed(ctx context.Context, c *fence.Closer, inventory []fence.Domain, replies []fence.Reply, proofs []fence.Attestation) error {
	for _, r := range replies { // a refusal first: then nothing closes any more
		if r.Answer != fence.AnswerClosed {
			if err := c.Reply(ctx, r); !errors.Is(err, fence.ErrG08) && !errors.Is(err, fence.ErrNotPositive) {
				return err
			}
		}
	}
	for _, l := range launchesOf(inventory) {
		answered, whole := answersOf(l, inventory, replies)
		var err error
		if whole {
			err = reply(ctx, c, answered)
		} else {
			err = exclude(ctx, c, inventory, l, proofs)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// answersOf are the answers that close something of l, and whether they close all that it has.
func answersOf(l record.Launch, inventory []fence.Domain, replies []fence.Reply) (answered []fence.Reply, whole bool) {
	whole = true
	for _, d := range inventory {
		if d.Launch != l {
			continue
		}
		i := slices.IndexFunc(replies, func(r fence.Reply) bool { return r.Domain == d.Key && r.Answer == fence.AnswerClosed })
		if i < 0 || d.Mounted {
			whole = false
			continue
		}
		answered = append(answered, replies[i])
	}
	return answered, whole
}

func reply(ctx context.Context, c *fence.Closer, answered []fence.Reply) error {
	for _, r := range answered {
		if err := c.Reply(ctx, r); err != nil && !errors.Is(err, fence.ErrNotPositive) {
			return err
		}
	}
	return nil
}

func exclude(ctx context.Context, c *fence.Closer, inventory []fence.Domain, l record.Launch, proofs []fence.Attestation) error {
	for _, p := range proofs {
		if slices.ContainsFunc(inventory, func(d fence.Domain) bool { return d.Launch == l && !p.Covers(d.Key) }) {
			continue
		}
		if _, err := c.Fence(ctx, p); err == nil || !errors.Is(err, fence.ErrNotPositive) {
			return err
		}
	}
	return nil
}

func launchesOf(inventory []fence.Domain) (out []record.Launch) {
	for _, d := range inventory {
		if !slices.Contains(out, d.Launch) {
			out = append(out, d.Launch)
		}
	}
	return out
}

// decoded are the promises as the log has them.
func (a *Attempt) decoded() (out []record.TransitionPromise, err error) {
	stored, err := a.c.cfg.Asks.Promises(a.id)
	for _, c := range stored {
		p, bad := record.DecodeTransitionPromise(c.Promise)
		out, err = append(out, p), errors.Join(err, bad)
	}
	return out, err
}

// answers are the closed rights of the C2 of both nodes, each for the launch that made the answer.
func (a *Attempt) answers(ctx context.Context) (out []fence.Reply, err error) {
	asked, ok, err := a.c.asked(a.id)
	if err != nil || !ok {
		return nil, errors.Join(err, fmt.Errorf("takeover: C4 without what D1 found (%t)", ok))
	}
	for _, l := range asked.Found.Pair {
		p, err := a.c.cfg.Asks.Load(ctx, transition.Key{Attempt: a.id, Code: participant.StepRights, Instance: l.Node})
		if err != nil {
			return nil, err
		}
		answer, _, err := participant.ReadResponse(p.Request, p.Stored)
		if err != nil {
			return nil, err
		}
		out = append(out, answer.Replies()...)
	}
	return out, nil
}

// inventory is what every old launch had: the rights that the authority gives it, and its views.
func (a *Attempt) inventory(ctx context.Context) ([]fence.Domain, error) {
	authority, hash := a.seen.authority, a.cmd.Authority
	launches, err := a.oldLaunches(ctx)
	if err != nil {
		return nil, err
	}
	told, err := a.c.cfg.Close.Exclusion.Domains(ctx, authority, a.seen.pair)
	if err != nil {
		return nil, &passing{"discovery", err}
	}
	if i := slices.IndexFunc(launches, func(l record.Launch) bool {
		return !slices.ContainsFunc(told, func(d fence.Domain) bool { return d.Launch == l })
	}); i >= 0 {
		return nil, &passing{"discovery", fmt.Errorf("takeover: C3 does not know launch %s of node %s, so it can miss others", launches[i].Incarnation, launches[i].Node)}
	}
	for _, d := range told {
		if !d.Valid() || d.Predecessor != hash {
			return nil, fmt.Errorf("takeover: %s is no domain of the authority", d.Key)
		}
	}
	// What the join records said once is kept like what a node said: a later reading without it is the wait above.
	if err := a.c.cfg.Asks.StoreTold(ctx, a.id, notIn(launches, told)); err != nil {
		return nil, err
	}
	var out []fence.Domain
	for _, d := range told {
		launches = append(launches, d.Launch)
		if d.Kind == fence.View {
			out = append(out, d)
		}
	}
	for i, l := range launches {
		if slices.Contains(launches[:i], l) {
			continue
		}
		for _, k := range participant.Rights(authority, hash, l) {
			out = append(out, fence.Domain{Key: k})
		}
	}
	return out, nil
}

// notIn are the launches of told that known does not have.
func notIn(known []record.Launch, told []fence.Domain) (out []record.Launch) {
	for _, d := range told {
		if !slices.Contains(known, d.Launch) {
			out = append(out, d.Launch)
		}
	}
	return out
}

// oldLaunches are A, B, and everybody whom this node or etcd knows from an attempt to end the authority: the pair of each,
// its controller, and whom the nodes told it of, as recheck keeps that before C4 comes here. A C that was started again had an earlier launch, which can have rights
// that no answer of the later one closes.
func (a *Attempt) oldLaunches(ctx context.Context) ([]record.Launch, error) {
	out := []record.Launch{a.seen.authority.Sequencer, a.seen.authority.OwnerPartner}
	began, err := a.c.begun(ctx, a.seen.volume(), a.cmd.Authority)
	if err != nil {
		return nil, err
	}
	reserved, err := a.controllers(ctx)
	return append(append(out, began...), reserved...), err
}

// controllers are those of every attempt against the authority that had the volume in etcd before
// this one, also of another node. Each names the one that it took the volume from, and none is ever deleted.
func (a *Attempt) controllers(ctx context.Context) (out []record.Launch, err error) {
	next := slices.Clone(a.reserved.Attempt.Supersedes)
	for done := map[record.UUID]bool{}; len(next) > 0; next = next[1:] {
		if done[next[0]] {
			continue
		}
		done[next[0]] = true
		rec, err := a.c.cfg.Etcd.GetAttempt(ctx, next[0])
		if err != nil && noAnswer(err) {
			return nil, &passing{BlockEtcdAnswer, err}
		}
		if err != nil {
			return nil, err
		}
		if slices.Contains(rec.Attempt.Predecessors, hex.EncodeToString(a.cmd.Authority[:])) {
			out = append(out, record.Launch(rec.Attempt.Controller))
			next = append(next, rec.Attempt.Supersedes...)
		}
	}
	return out, nil
}

// durable is the log of a Closer: a close counts only once its record is synced.
type durable struct{ a *Attempt }

func (d durable) AppendCompletion(ctx context.Context, c fence.Completion) error {
	return d.a.c.cfg.Asks.StoreClosed(ctx, d.a.id, c)
}

// written is the log of a Closer that only checks: the record of each close has to be there.
type written []fence.Completion

func (w written) AppendCompletion(_ context.Context, c fence.Completion) error {
	if !slices.ContainsFunc(w, func(x fence.Completion) bool { return x.Domain == c.Domain }) {
		return fmt.Errorf("takeover: no record of the close of %s", c.Domain)
	}
	return nil
}

// closeStands is the check of C4 without an effect.
func (a *Attempt) closeStands(ctx context.Context) (bool, error) {
	stored, err := a.c.cfg.Asks.Closed(a.id)
	if err != nil {
		return false, err
	}
	st, err := a.closed(ctx, written(stored))
	if errors.Is(err, fence.ErrFailed) || errors.Is(err, fence.ErrRediscover) || errors.Is(err, fence.ErrQuarantine) {
		return false, nil
	}
	return st.Complete, err
}
