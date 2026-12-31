package exclusion

// A guest that is in another launch by now, and no join record names that: A's guest was started again behind the close, where its
// daemon gets no record any more (JOINS_CLOSED), or a record is stale.

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

// nextLaunch is why a recorded stop is no proof yet: the guest is in the launch at by now. A stale record says that a daemon runs in the
// launch that ended, and it runs in this one. So this one has to be over too, and then both are, whichever the daemon was in.
type nextLaunch struct {
	at     codec.Target
	views  []record.UUID // by the inventory of the broker
	nonce  record.Hash   // of the question about the launch before, zero if there is no answer to keep
	answer []byte
}

func (n *nextLaunch) Error() string {
	return fmt.Sprintf("exclusion: the guest of node %v is in launch %v by now, and no join record names that: start its daemon with the launch that the host handed in, or stop the guest by the broker",
		n.at.Launch.Node, n.at.Launch.Launch)
}

func nextOf(err error) *nextLaunch {
	if n := new(nextLaunch); errors.As(err, &n) {
		return n
	}
	return nil
}

// unjoined refuses a recorded stop that names another launch of the guest, unless a join record names that or this attempt has the proof of
// its end. The question of I5 opens nothing anew and does not ask.
func (e *Excluder) unjoined(attempt record.UUID, g guest, nonce record.Hash, answer []byte) error {
	s, err := codec.OpenRecordedStop(answer, e.key)
	if err != nil || g.again {
		return err
	}
	for _, p := range s.Present {
		if p.Target.VM != g.VM || p.Target == g.Target || slices.Contains(g.joined, p.Target) {
			continue
		}
		if _, over, err := e.proven(attempt, p.Target); over || err != nil {
			return err
		}
		n := &nextLaunch{at: p.Target, views: distinct(p.Views), nonce: nonce, answer: answer}
		e.mu.Lock()
		e.moved[of{attempt, g.Target, false}] = n
		e.mu.Unlock()
		return takeover.WaitFor("discovery", n)
	}
	return nil
}

// behind is the launch that the guest of g is in by now, if err says so, or if g itself cannot be asked about at the moment and the last answer
// said so. It is nil if that launch is proven to be over.
func (e *Excluder) behind(attempt record.UUID, g guest, err error) (*nextLaunch, error) {
	if n := nextOf(err); n != nil || takeover.WaitReason(err) == "" || errors.Is(err, ErrNotStopped) {
		return n, nil
	}
	all, bad := e.cfg.Asks.Exchanges(attempt)
	if bad != nil {
		return nil, bad
	}
	for _, x := range slices.Backward(all) { // the broker answers no question about a guest while a request of it is open
		if x.Question || x.Target.VM != g.VM || x.Target == g.Target || slices.Contains(g.joined, x.Target) || !x.Open() {
			continue
		}
		r, bad := codec.DecodeRequest(x.Sent, codec.Form1)
		return &nextLaunch{at: x.Target, views: r.Views}, bad
	}
	e.mu.Lock()
	n := e.moved[of{attempt, g.Target, false}]
	e.mu.Unlock()
	if n == nil {
		return nil, nil
	}
	if _, over, bad := e.proven(attempt, n.at); over || bad != nil {
		return nil, bad
	}
	return &nextLaunch{at: n.at, views: n.views}, nil
}

// proveNext proves the end of n, as that of any launch: by a recorded stop, or, at the node outside the pair, by a stop that a person
// approves. With it the answer about g counts.
func (e *Excluder) proveNext(ctx context.Context, c takeover.Case, g guest, n *nextLaunch) error {
	open, bad := e.stopIsOpen(c.Attempt, n.at)
	if bad != nil {
		return bad
	}
	next := guest{Target: n.at, generations: g.generations, views: n.views, joined: append(slices.Clone(g.joined), n.at), mayStop: g.mayStop && !open}
	bad = e.prove(ctx, c, next, nil) // the broker said that the guest is in it, so a stop of it helps whatever came before
	switch reason := takeover.WaitReason(bad); {
	case bad == nil && len(n.answer) == 0:
		return waitClose(g.node(), "exclusion: launch %v of the guest of node %v is over, and the broker is asked about the one before again", n.at.Launch.Launch, g.node())
	case bad == nil:
		return e.accept(ctx, c, g, n.nonce, n.answer)
	case e.notStopped(c.Attempt, next, bad) && errors.Is(bad, ErrRefused): // else nobody hears why the stop that a person approved does not come
		return takeover.WaitFor("discovery", fmt.Errorf("%w; the stop was asked for: %v", n, bad)) //nolint:errorlint // its word about a stop is not one about g
	case e.notStopped(c.Attempt, next, bad):
		return takeover.WaitFor("discovery", n)
	case reason != "":
		return takeover.WaitFor(reason, fmt.Errorf("the guest is in launch %v by now, which no join record names: %w", n.at.Launch.Launch, bad))
	}
	return bad
}

// stopIsOpen: a request for another launch of the guest of t has no answer yet, and nothing else proves the end of that one. The log takes
// no second one beside it.
func (e *Excluder) stopIsOpen(attempt record.UUID, t codec.Target) (bool, error) {
	all, err := e.cfg.Asks.Exchanges(attempt)
	return slices.ContainsFunc(all, func(x participant.Exchange) bool {
		return !x.Question && x.Target.VM == t.VM && x.Target != t && x.Open() &&
			!slices.ContainsFunc(all, func(y participant.Exchange) bool { return y.Target == x.Target && len(y.Proof) != 0 })
	}), err
}
