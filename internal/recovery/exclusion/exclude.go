package exclusion

// C3 itself: what is asked, in which order, and what is synced before what.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// StoredBytes implements takeover.Excluder. A question is not among them: it stops nothing, and it is never sent twice.
func (e *Excluder) StoredBytes(_ context.Context, attempt, node record.UUID) ([]record.Hash, error) {
	all, err := e.cfg.Asks.Exchanges(attempt)
	if err != nil {
		return nil, err
	}
	var out []record.Hash
	for _, x := range all {
		if !x.Question && x.Target.Launch.Node == node {
			out = append(out, sha256.Sum256(x.Sent))
		}
	}
	slices.SortFunc(out, func(a, b record.Hash) int { return bytes.Compare(a[:], b[:]) })
	return out, nil
}

// Exclude implements takeover.Excluder. First comes every launch that only a recorded stop can close, of whichever node: if
// one of them has none, stopping A would be for nothing.
func (e *Excluder) Exclude(ctx context.Context, c takeover.Case, node record.UUID) (transition.Outcome, error) {
	guests, err := e.guests(ctx, c)
	if err != nil {
		return transition.Outcome{}, err
	}
	for _, g := range guests {
		if !g.mayStop {
			if err := e.prove(ctx, c, g, guests); err != nil {
				return transition.Outcome{}, err
			}
		}
	}
	var out transition.Outcome
	for _, g := range guests {
		if g.node() != node {
			continue
		}
		if err := e.prove(ctx, c, g, guests); err != nil {
			return transition.Outcome{}, err
		}
		x, _, err := e.proven(c.Attempt, g.Target)
		if err != nil {
			return transition.Outcome{}, err
		}
		out.Evidence = append(out.Evidence, transition.Evidence{Class: transition.ClassFence, Digest: sha256.Sum256(x.Proof), Locator: bytes.Clone(x.Nonce[:])})
	}
	return out, nil
}

// proven is the exchange with the proof of the end of t, false without one.
func (e *Excluder) proven(attempt record.UUID, t codec.Target) (participant.Exchange, bool, error) {
	all, err := e.cfg.Asks.Exchanges(attempt)
	i := slices.IndexFunc(all, func(x participant.Exchange) bool { return x.Target == t && len(x.Proof) != 0 })
	if err != nil || i < 0 {
		return participant.Exchange{}, false, err
	}
	return all[i], true, nil
}

// prove comes back without an error only when the proof of g's end is in the log of the attempt, and its floor at both
// nodes of the pair.
func (e *Excluder) prove(ctx context.Context, c takeover.Case, g guest, all []guest) (why error) {
	x, ok, err := e.proven(c.Attempt, g.Target)
	if err != nil {
		return err
	}
	if ok {
		return e.keep(ctx, c, g, x.Proof)
	}
	open, err := e.openRequest(c.Attempt, g.Target)
	if err != nil {
		return err
	}
	var stale error // why the open request gave no proof
	if open != nil {
		defer func() { e.refusalEnds(open.Nonce, why) }()
		if stale = e.submit(ctx, c, g, *open); !errors.Is(stale, codec.ErrGuard) && !errors.Is(stale, errNotAbove) && !errors.Is(stale, ErrRefused) {
			return stale
		}
		// The guest was stopped for this very request, and the guard went on since, as by a recovery launch, or the floor is not
		// below the attestation. Or the broker refused the request, perhaps for good, as the launch was stopped for somebody else. A
		// recorded stop says what is true now, and is held against the same floor. Without an answer the request can be under way still,
		// and then nothing is asked beside it.
	}
	err = e.question(ctx, c, g)
	if n, bad := e.behind(c.Attempt, g, err); n != nil || bad != nil {
		if bad != nil {
			return bad
		}
		return e.proveNext(ctx, c, g, n)
	}
	if reason := takeover.WaitReason(err); stale != nil && reason != "" {
		return takeover.WaitFor(reason, fmt.Errorf("%w; %w", stale, err))
	}
	if !g.mayStop || !e.notStopped(c.Attempt, g, err) {
		return err
	}
	return e.order(ctx, c, g, all)
}

// errNotAbove: an attestation has no history, so at the revision of the floor it says nothing about which of the two came first.
// Both can be true, as a stop revokes nothing anew behind one that ended UNKNOWN. Of a store that was put back it is a sign too,
// and there the recorded stop is refused for the same floor.
var errNotAbove = errors.New("exclusion: the attestation does not raise the floor")

// errPaused: the broker is asked again later.
var errPaused = errors.New("the broker had no proof")

// notStopped: err is the broker's word that it knows no stop of g, or that was its last word and it is asked again later. Until then a person is
// waited for by it, and an approval counts at once.
func (e *Excluder) notStopped(attempt record.UUID, g guest, err error) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return errors.Is(err, ErrNotStopped) || errors.Is(err, errPaused) && e.unstopped[of{attempt, g.Target, g.again}]
}

func (e *Excluder) openRequest(attempt record.UUID, t codec.Target) (*participant.Exchange, error) {
	all, err := e.cfg.Asks.Exchanges(attempt)
	i := slices.IndexFunc(all, func(x participant.Exchange) bool { return !x.Question && x.Target == t && x.Open() })
	if err != nil || i < 0 {
		return nil, err
	}
	return &all[i], nil
}

// order stores a request for a stop, and sends nothing: the INTENT of C3 has to name it first. The broker said just now that
// it knows no stop of this launch.
func (e *Excluder) order(ctx context.Context, c takeover.Case, g guest, guests []guest) error {
	if err := e.alone(ctx, c, g, guests); err != nil {
		return err
	}
	earlier, err := e.authorizations(c.Attempt, g.VM)
	if err != nil {
		return err
	}
	run, err := e.run(ctx, c, g)
	if err != nil {
		return err
	}
	o := Order{Attempt: c.Attempt, Run: run, Target: g.Target, Predecessors: c.Predecessors, Successors: c.Successors, Generations: g.generations, Views: g.views}
	plan, authorization, err := e.cfg.Orders.Stop(ctx, o, slices.Clone(earlier))
	if err == nil && slices.ContainsFunc(earlier, func(a record.Artifact) bool { return a.ID == authorization.ID || a.SHA256 == authorization.SHA256 }) {
		err = errors.New("the authorization was for the stop before")
	}
	if takeover.WaitReason(err) != "" {
		return err
	}
	if err != nil {
		return waitClose(g.node(), "exclusion: nobody approved a stop of the guest of node %v: %w", g.node(), err)
	}
	nonce, err := e.nonce()
	if err != nil {
		return err
	}
	raw, err := codec.EncodeRequest(codec.Request{Form: codec.Form1, Run: run, PolicySHA256: codec.PolicyDigest(), AllowlistSHA256: e.digest, Recovery: c.Attempt, Target: g.Target,
		Form1:              codec.Form1Binding{PlanSHA256: plan, Predecessors: c.Predecessors, Successors: c.Successors},
		ServingGenerations: g.generations, Views: g.views, Nonce: nonce, Authorization: authorization})
	if err != nil {
		return waitClose(g.node(), "exclusion: no request can be made: %w", err)
	}
	if err := e.cfg.Asks.StoreSent(ctx, c.Attempt, participant.Exchange{Target: g.Target, Nonce: nonce, Sent: raw}); err != nil {
		return err
	}
	return waitClose(g.node(), "exclusion: the request for the stop is stored and will be sent")
}

func (e *Excluder) run(ctx context.Context, c takeover.Case, g guest) (record.UUID, error) {
	run, err := e.cfg.Orders.Run(ctx, c.Attempt, g.Target)
	if err != nil && takeover.WaitReason(err) == "" {
		err = waitClose(g.node(), "exclusion: no approved run: %w", err)
	}
	return run, err
}

// alone: every other launch of the guest that has to have ended is proven, as by the start of this one. Only one of two can still run. The other
// one ended, and if no record says that, a stop of this one would not help.
func (e *Excluder) alone(ctx context.Context, c takeover.Case, g guest, guests []guest) error {
	for _, o := range guests {
		if o.VM != g.VM || o.Target == g.Target {
			continue
		}
		_, ok, err := e.proven(c.Attempt, o.Target)
		if err == nil && !ok {
			err = e.question(ctx, c, o)
		}
		if errors.Is(err, ErrNotStopped) {
			return waitClose(g.node(), "exclusion: two launches of the guest of node %v have no recorded stop, %v and %v, and neither is over by a later start: no stop proves both (%v)", g.node(), g.Launch.Launch, o.Launch.Launch, err)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (e *Excluder) authorizations(attempt, vm record.UUID) (out []record.Artifact, err error) {
	all, err := e.cfg.Asks.Exchanges(attempt)
	for _, x := range all {
		if x.Question || x.Target.VM != vm {
			continue
		}
		r, err := codec.DecodeRequest(x.Sent, codec.Form1)
		if err != nil {
			return nil, err
		}
		out = append(out, r.Authorization)
	}
	return out, err
}

// submit sends the stored bytes, the first time or again. Only the broker's own UNKNOWN ends the operation for this node.
func (e *Excluder) submit(ctx context.Context, c takeover.Case, g guest, x participant.Exchange) error {
	res, err := e.sends(ctx, x)
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case err != nil:
		return waitClose(g.node(), "exclusion: the broker did not say how the stop ended: %w", err)
	case res.Unknown && len(res.Attestation) == 0:
		if err := e.cfg.Asks.StoreUnknown(ctx, c.Attempt, x.Nonce, res.Reason); err != nil {
			return err
		}
		return waitClose(g.node(), "exclusion: the stop ended UNKNOWN (%s): a person has to approve another one", res.Reason)
	case res.Unknown || len(res.Attestation) == 0:
		return waitClose(g.node(), "exclusion: the broker gave no answer that means anything")
	}
	floor, err := e.floor(ctx, c, g)
	if err != nil {
		return err
	}
	_, made, err := e.check(c.Attempt, x, res.Attestation, func(vm record.UUID, l codec.NodeLaunch, b codec.GuardBinding) error {
		call, cancel := e.cfg.Clock.WithTimeout(ctx, shortTime)
		defer cancel()
		return e.cfg.Broker.Current(call, vm, l, b)
	})
	if err != nil {
		if !errors.Is(err, codec.ErrGuard) {
			e.drop(x.Nonce) // it can be what the way did to it, so the broker is asked for it again
		}
		return waitClose(g.node(), "exclusion: the attestation is no proof: %w", err)
	}
	if made != floor && !participant.FloorRises(floor, made) {
		return waitClose(g.node(), "%w: it is of revision %d of the guard, and revision %d was accepted before", errNotAbove, made.Guard().Revision, floor.Guard().Revision)
	}
	if err = e.accept(ctx, c, g, x.Nonce, res.Attestation); err == nil {
		e.drop(x.Nonce)
	}
	return err
}

// refusalEnds forgets that the broker refused a request, so that the next try sends it again, unless a question behind the refusal waits for its
// answer: one ask lies there at a time, and the request would take its place each time.
func (e *Excluder) refusalEnds(nonce record.Hash, why error) {
	if errors.Is(why, ErrStillAsked) || errors.Is(why, ErrNotSent) {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.refused, nonce)
}

func (e *Excluder) drop(nonce record.Hash) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.taken, nonce)
}

// sends gives how the operation of x ended. An attestation is kept until it is accepted. Whoever carries the files slowly brings no word
// about its guard in the time of a call. Then the recorded stop is asked for, and each try comes that far only without a new submit. So
// it is with a refusal, up to the answer to the question behind it.
func (e *Excluder) sends(ctx context.Context, x participant.Exchange) (Result, error) {
	e.mu.Lock()
	had, refused := e.taken[x.Nonce], e.refused[x.Nonce]
	e.mu.Unlock()
	if had != nil || refused != nil {
		return Result{Attestation: had}, refused
	}
	call, cancel := e.cfg.Clock.WithTimeout(ctx, stopTime)
	defer cancel()
	res, err := e.cfg.Broker.Submit(call, bytes.Clone(x.Sent))
	e.mu.Lock()
	defer e.mu.Unlock()
	if err == nil && !res.Unknown && len(res.Attestation) > 0 {
		e.taken[x.Nonce] = bytes.Clone(res.Attestation)
	}
	if errors.Is(err, ErrRefused) {
		e.refused[x.Nonce] = err
	}
	return res, err
}

// question asks whether the broker recorded a stop of g, or whether the guest was started again since, or at a cold start the host. A later
// start of the guest needs no word of the operator: it says of this launch what a stop says, whatever else runs.
// ErrNotStopped comes through as it is.
func (e *Excluder) question(ctx context.Context, c takeover.Case, g guest) error {
	q, err := e.ask(ctx, c, g)
	if err != nil {
		return err
	}
	answer, err := e.sendQuestion(ctx, c.Attempt, g, q)
	if q.LaterStart && errors.Is(err, ErrNotUnderstood) && ctx.Err() == nil {
		// An older broker. What it can read takes less for an end, so its answer is no weaker, and it means what it meant to a node of its build.
		// The next question has the new form again, as the broker can be another one by then.
		q.LaterStart = false
		if q, err = e.draw(ctx, c.Attempt, g, q); err != nil {
			return err
		}
		if answer, err = e.sendQuestion(ctx, c.Attempt, g, q); err != nil {
			err = fmt.Errorf("%w, so it was asked for less: %w", ErrNotUnderstood, err)
		}
	}
	e.mu.Lock()
	e.unstopped[of{c.Attempt, g.Target, g.again}] = errors.Is(err, ErrNotStopped)
	e.mu.Unlock()
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, ErrNotStopped):
		return waitClose(g.node(), "exclusion: launch %v of the guest of node %v: %w", g.Launch.Launch, g.node(), err)
	case err != nil:
		return waitClose(g.node(), "exclusion: the broker gave no recorded stop: %w", err)
	}
	x := participant.Exchange{Question: true, Again: g.again, Target: g.Target, Nonce: q.Nonce, Sent: participant.QuestionBytes(q)}
	if _, _, err := e.checkAnswer(x, answer); err != nil {
		return waitClose(g.node(), "exclusion: the answer is no proof: %w", err)
	}
	if err := e.unjoined(c.Attempt, g, q.Nonce, answer); err != nil {
		return err
	}
	return e.accept(ctx, c, g, q.Nonce, answer)
}

// sendQuestion asks once. A question that still waits for its answer, or never left, is kept for the next try.
func (e *Excluder) sendQuestion(ctx context.Context, attempt record.UUID, g guest, q codec.StopQuestion) ([]byte, error) {
	call, cancel := e.cfg.Clock.WithTimeout(ctx, shortTime)
	defer cancel()
	answer, err := e.cfg.Broker.RecordedStop(call, q)
	if errors.Is(err, ErrNotSent) || errors.Is(err, ErrStillAsked) {
		e.mu.Lock()
		defer e.mu.Unlock()
		e.open[q.Nonce] = q
		delete(e.next, of{attempt, g.Target, g.again})
	}
	return answer, err
}

// ask gives the question to send, which is in the log. It is a new one, with a new nonce, unless the last one still waits for its
// answer or surely never left this node, and the floor is still the same. That one can be in the older form.
func (e *Excluder) ask(ctx context.Context, c takeover.Case, g guest) (q codec.StopQuestion, err error) {
	floor, err := e.floor(ctx, c, g)
	if err != nil {
		return q, err
	}
	all, err := e.cfg.Asks.Exchanges(c.Attempt)
	if err != nil {
		return q, err
	}
	n := 0
	var last record.Hash
	for _, x := range all {
		if x.Question && x.Target == g.Target && x.Again == g.again {
			n, last = n+1, x.Nonce
		}
	}
	run, err := e.run(ctx, c, g)
	if err != nil {
		return q, err
	}
	q = codec.StopQuestion{Run: run, Attempt: c.Attempt, Promise: sha256.Sum256(c.Promise), Target: g.Target, Views: g.views, Floor: floor, HostBoot: c.Cold, LaterStart: true}
	if old, ok := e.again(last); ok {
		same := q
		same.Nonce, same.LaterStart = last, old.LaterStart
		if bytes.Equal(participant.QuestionBytes(old), participant.QuestionBytes(same)) {
			return same, nil
		}
	}
	if err := e.pause(c.Attempt, g, n); err != nil {
		return q, err
	}
	return e.draw(ctx, c.Attempt, g, q)
}

// draw gives q a nonce of its own and stores it.
func (e *Excluder) draw(ctx context.Context, attempt record.UUID, g guest, q codec.StopQuestion) (_ codec.StopQuestion, err error) {
	if q.Nonce, err = e.nonce(); err != nil {
		return q, err
	}
	return q, e.cfg.Asks.StoreSent(ctx, attempt, participant.Exchange{Question: true, Again: g.again, Target: g.Target, Nonce: q.Nonce, Sent: participant.QuestionBytes(q)})
}

// again takes a question that is to be sent as it is, once.
func (e *Excluder) again(nonce record.Hash) (codec.StopQuestion, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	q, ok := e.open[nonce]
	delete(e.open, nonce)
	return q, ok
}

// pause keeps the questions apart, as each one takes room in the log of the attempt. n were asked before.
func (e *Excluder) pause(attempt record.UUID, g guest, n int) error {
	if n >= maxQuestions && !g.again { // behind I4 the same attempt goes on with every new command, so there is no other one to ask for it
		return waitCommand(g.node(), "exclusion: the broker was asked %d times about this launch: a person gives a new command when it can answer", n)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.cfg.Clock.Now()
	if next := e.next[of{attempt, g.Target, g.again}]; now.Before(next) {
		return waitClose(g.node(), "exclusion: %w, and is asked again in %v", errPaused, next.Sub(now).Round(time.Second))
	}
	e.next[of{attempt, g.Target, g.again}] = now.Add(min(time.Duration(n+1)*firstPause, mostPause))
	return nil
}

// accept syncs the proof with its exchange, and then the floor that it makes. Nothing relies on it before both are there.
func (e *Excluder) accept(ctx context.Context, c takeover.Case, g guest, nonce record.Hash, signed []byte) error {
	if err := e.cfg.Asks.StoreProof(ctx, c.Attempt, nonce, signed); err != nil {
		return err
	}
	return e.keep(ctx, c, g, signed)
}

// keep brings what was accepted to both nodes of the pair. Any two pairs of three nodes have one in common, so a later
// attempt of whichever pair finds it, also if one node is gone for good.
func (e *Excluder) keep(ctx context.Context, c takeover.Case, g guest, signed []byte) error {
	for _, l := range c.Pair {
		f, err := e.cfg.Floors(l.Node)
		if err == nil {
			err = f.Keep(ctx, g.VM, signed)
		}
		if err != nil {
			return floorWait(l.Node, err)
		}
	}
	return nil
}

// floor is the highest that a node of the pair has. If one of them does not know its own, the other one's can be too low.
func (e *Excluder) floor(ctx context.Context, c takeover.Case, g guest) (codec.Floor, error) {
	var kept [2][]byte
	for i, l := range c.Pair {
		f, err := e.cfg.Floors(l.Node)
		if err == nil {
			kept[i], err = f.Floor(ctx, g.VM)
		}
		if err == nil {
			_, err = participant.FloorOf(kept[i], g.VM, e.key)
		}
		if err != nil {
			return codec.Floor{}, floorWait(l.Node, err)
		}
	}
	top, err := participant.HighestFloor(kept[0], kept[1], g.VM, e.key)
	if err != nil {
		return codec.Floor{}, floorWait(c.Pair[0].Node, err)
	}
	return participant.FloorOf(top, g.VM, e.key)
}

func floorWait(node record.UUID, err error) error {
	name := takeover.FloorUnknown
	if errors.Is(err, participant.ErrFloorLost) {
		name = "floor-lost:"
	} else if errors.Is(err, participant.ErrFloorConflict) {
		name = "floor-conflict:"
	}
	return takeover.WaitFor(name+node.String(), err)
}
