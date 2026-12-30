package etcdgate

// The way back after an etcd that was restored from an old copy, or that is another one: a person names the etcd that is
// the right one (docs/spec/Takeover/08-rc01-close-and-notes.md, "The way back after a restored etcd").

import (
	"context"
	"fmt"

	"git.buetow.org/homelabfs/internal/coord"
)

// Etcd is what a person names: the ID of an etcd, and a revision that it has reached.
type Etcd struct {
	Store    uint64
	Revision int64
}

// Refused is why an etcd was not accepted. Nothing was changed.
type Refused struct{ Name, Reason string }

func (r *Refused) Error() string { return r.Name + ": " + r.Reason }

// The names of a Refused.
const (
	NotWaiting  = "GATE_DOES_NOT_WAIT_FOR_IT"
	GateEnded   = "GATE_CLOSED_FOR_GOOD"
	NoAuthority = "NO_AUTHORITY_HERE"
	NoAnswer    = "ETCD_NO_ANSWER"
	OtherEtcd   = "OTHER_ETCD"
	Forgot      = "ETCD_FORGOT_WHAT_THIS_NODE_SAW"
)

// Accept forgets what the looks before saw and goes on with the named etcd. It opens nothing: the three conditions decide
// on the next look as ever. others asks whoever else can know that it is the wrong one; no look waits for that.
func (k *Keeper) Accept(ctx context.Context, named Etcd, others func(context.Context, coord.GateLook) error) error {
	var look coord.GateLook
	if err := k.alone(ctx, func() (err error) { look, err = k.offered(ctx, named); return err }); err != nil {
		return err
	}
	if err := others(ctx, look); err != nil {
		return err
	}
	return k.alone(ctx, func() error {
		look, err := k.offered(ctx, named) // it is still the same one, and still has what this node saw
		if err != nil {
			return err
		}
		k.seen = history{store: look.Store, revision: look.Revision, keys: revisions(look)}
		k.round(ctx)
		return nil
	})
}

// alone runs f while no Round runs.
func (k *Keeper) alone(ctx context.Context, f func() error) error {
	select {
	case k.turn <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-k.turn }()
	return f()
}

// offered looks, and refuses an etcd that can be told to be wrong here. What this node saw of the grant, the
// activation and the reservation has to be there at its very revisions, as a copy keeps them: one that is missing was
// forgotten, and one that is new was written by somebody who had only the copy.
func (k *Keeper) offered(ctx context.Context, named Etcd) (look coord.GateLook, err error) {
	a, hash, ok := k.cfg.Node.Installed()
	switch {
	case !ok || len(a.Volumes) != 1 || hash != k.hash:
		return look, &Refused{NoAuthority, "this node has no authority that its gate knows"}
	case k.ended:
		return look, &Refused{GateEnded, "an attempt after the installed authority was seen: " + k.Status().Cause}
	case k.Status().State == Open: // before the look: what that finds is for a round, which closes the gate and writes it down
		return look, &Refused{NotWaiting, "the gate is open"}
	}
	if look, err = k.cfg.Reader.GateLook(ctx, a.Volumes[0].Volume, k.cfg.Node.Local().Node); err != nil {
		return look, &Refused{NoAnswer, err.Error()}
	}
	seen := k.seen
	switch {
	case look.Store != named.Store || look.Revision < named.Revision:
		return look, &Refused{OtherEtcd, fmt.Sprintf("etcd %x at revision %d answers, and %x with at least %d is named", look.Store, look.Revision, named.Store, named.Revision)}
	case seen.follows(look) == "":
		return look, &Refused{NotWaiting, "nothing says that etcd is another one than before"}
	}
	for i, what := range [...]string{"grant", "activation", "reservation"} {
		if now, was := revisions(look)[i], k.seen.keys[i]; now != was {
			return look, &Refused{Forgot, fmt.Sprintf("this node saw the %s at revision %d, and etcd has it at %d (0 is none)", what, was, now)}
		}
	}
	return look, nil
}
