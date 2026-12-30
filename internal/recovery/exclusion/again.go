package exclusion

// The question of I5 (task ad5, T12; docs/spec/Takeover/19-the-successor.md, "I5 and V1").

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"slices"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// Again implements takeover.Excluder. It is no order: a broker that does not know the stop any more has lost what it signed, and then
// the attempt waits for a person. The answer is held against the floor of both nodes, so an old copy of the broker's store is refused.
func (e *Excluder) Again(ctx context.Context, c takeover.Case) (out []transition.Evidence, err error) {
	guests, err := e.guests(ctx, c)
	if err != nil {
		return nil, err
	}
	for _, g := range guests {
		g.again = true
		if _, ok, err := e.proven(c.Attempt, g.Target); err != nil {
			return nil, err
		} else if !ok {
			return nil, waitClose(g.node(), "exclusion: launch %v of the guest of node %v was not closed at C3", g.Launch.Launch, g.node())
		}
		x, ok, err := e.confirmed(c.Attempt, g.Target)
		if err == nil && ok {
			err = e.keep(ctx, c, g, x.Proof) // the process can have ended before the floor was synced
		} else if err == nil {
			err = e.question(ctx, c, g)
			if err == nil {
				x, _, err = e.confirmed(c.Attempt, g.Target)
			}
		}
		if err != nil {
			return nil, err
		}
		out = append(out, transition.Evidence{Class: transition.ClassFence, Digest: sha256.Sum256(x.Proof), Locator: bytes.Clone(x.Nonce[:])})
	}
	if len(out) == 0 {
		return nil, errors.New("exclusion: I5 without a launch that C3 closed")
	}
	return out, nil
}

// confirmed is the exchange with the answer to a question of I5 about t, false without one.
func (e *Excluder) confirmed(attempt record.UUID, t codec.Target) (participant.Exchange, bool, error) {
	all, err := e.cfg.Asks.Exchanges(attempt)
	i := slices.IndexFunc(all, func(x participant.Exchange) bool { return x.Again && x.Target == t && len(x.Proof) != 0 })
	if err != nil || i < 0 {
		return participant.Exchange{}, false, err
	}
	return all[i], true, nil
}
