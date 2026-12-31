package brokerrun

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/brokerend"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/exclusion"
	"git.buetow.org/homelabfs/internal/recovery/exclusion/brokerfiles"
)

// round ends what is over, guest by guest, and then answers what can be answered. The error is for the whole run.
func (e *run) round(ctx context.Context, s brokerend.Store, b *fencebroker.Broker, v sight) error {
	asked := map[record.Hash]bool{}
	for _, q := range v.now {
		if q.Kind == brokerfiles.Submit {
			asked[sha256.Sum256(q.Body)] = true
		}
	}
	for _, o := range v.Can {
		vm := o.Target.VM
		if e.watch.Failed(vm) != nil || asked[o.Request] { // the same request goes on with it below
			continue
		}
		err := b.EndExpiredOf(ctx, vm)
		if said := e.ended(s, o); said != nil {
			return errors.Join(said, err)
		}
		if ctx.Err() != nil {
			return refusal(ctx.Err())
		}
		if errors.Is(err, fencebroker.ErrOpen) { // a look said no: it has its 120 s for another one
			if err := e.say("%v", err); err != nil {
				return err
			}
		} else if err != nil {
			e.watch.Fail(vm, err)
		}
	}
	for _, q := range v.now {
		later, err := e.answers(ctx, s, b, q)
		if err != nil {
			return err
		}
		if later && q.Kind == brokerfiles.Submit { // its operation may be open now, and no other guest is stopped beside it
			return nil
		}
	}
	return nil
}

// ended says how o ended, if it did, as its state in the store has it.
func (e *run) ended(s fencebroker.Reader, o fencebroker.OpenOperation) error {
	what := fmt.Sprintf("%s operation %x of run %v", e.watch.Name(o.Target.VM), o.Request[:8], o.Run)
	step, err := fencebroker.StepOf(s, o.Request)
	if err != nil {
		return errors.Join(e.say("%s: nobody knows whether it ended", what), refusal(err))
	}
	if step != fencebroker.StepCompleted && step != fencebroker.StepUnknown {
		return nil
	}
	return e.say("%s ended %v", what, step)
}

func (e *run) answers(ctx context.Context, s brokerend.Store, b *fencebroker.Broker, q brokerfiles.Ask) (later bool, _ error) {
	c := &client{run: e, store: s, broker: b}
	said, err := brokerfiles.Answer(ctx, e.Calls, q, c)
	switch {
	case errors.Is(err, brokerfiles.ErrLater):
		if c.never {
			e.tried[q.Name] = err
		}
		return true, e.say("%s is not answered yet: %v", q.Name, err)
	case err != nil:
		return false, refusal(fmt.Errorf("%s: %w", q.Name, err))
	}
	if c.wrong {
		e.wrong = append(e.wrong, fmt.Errorf("%s was answered with %s", q.Name, said))
	}
	return false, e.say("answered %s: %s", q.Name, said)
}

// client is the broker as the answers want it, for one ask.
type client struct {
	*run
	store  brokerend.Store
	broker *fencebroker.Broker
	never  bool // this run cannot answer it
	wrong  bool // the answer is an error or UNKNOWN
}

var _ exclusion.Broker = (*client)(nil)

func (c *client) later(err error) error { return fmt.Errorf("%w: %w", brokerfiles.ErrLater, err) }

func (c *client) Submit(ctx context.Context, raw []byte) (exclusion.Result, error) {
	d := record.Hash(sha256.Sum256(raw))
	settled, err := fencebroker.Settled(c.store, raw)
	if err != nil {
		c.never = true
		return exclusion.Result{}, c.later(err)
	}
	if _, err := fencebroker.StepOf(c.store, d); errors.Is(err, fencebroker.ErrNotFound) && !settled {
		if err := c.before(ctx, raw, d); err != nil {
			c.wrong = true
			return exclusion.Result{}, err
		}
	}
	r, err := c.broker.Submit(ctx, raw)
	if err == nil {
		c.wrong = r.Outcome != fencebroker.Completed
		return exclusion.Result{Attestation: r.Attestation, Unknown: r.Outcome == fencebroker.Unknown, Reason: r.Reason}, nil
	}
	// The word that nothing is under way must be true: so only a request that was never accepted is answered with the error.
	if step, missing := fencebroker.StepOf(c.store, d); !errors.Is(missing, fencebroker.ErrNotFound) {
		if req, bad := codec.DecodeRequest(raw, codec.Form1); bad == nil && !errors.Is(err, fencebroker.ErrOpen) && ctx.Err() == nil {
			// Only a refused look is worth another try.
			c.never = true
			if missing != nil || step != fencebroker.StepCompleted && step != fencebroker.StepUnknown {
				// Else the 120 s would never end it, as nobody but this request goes on with it here.
				c.watch.Fail(req.Target.VM, err)
			}
		}
		return exclusion.Result{}, c.later(errors.Join(err, missing))
	}
	if !settled && !slices.ContainsFunc(refusals, func(r error) bool { return errors.Is(err, r) }) { // the store could not be written, say
		c.never = true
		return exclusion.Result{}, c.later(err)
	}
	c.wrong = true
	return exclusion.Result{}, err
}

// refusals are what the broker says against a request itself.
var refusals = []error{fencebroker.ErrTarget, fencebroker.ErrBinding, fencebroker.ErrCollateral, fencebroker.ErrConflict, fencebroker.ErrInhibited, fencebroker.ErrIncident}

// before is what has to be true of the host before a new request: no guest can start round the guard, and this launch is watched. A launch that
// nobody watches would be stopped for nothing, as nothing proves its end.
func (c *client) before(ctx context.Context, raw []byte, d record.Hash) error {
	for _, t := range c.allow.Targets {
		s, err := c.Host.Look(ctx, t, c.Clock.Now().Add(fencebroker.RPCBudget))
		if err != nil {
			return fmt.Errorf("the host does not say whether the launch guard of %s is closed: %w", t.Name, err)
		}
		if !s.Closed {
			return fmt.Errorf("the launch guard of %s is not closed", t.Name)
		}
	}
	req, err := codec.DecodeRequest(raw, codec.Form1)
	if err != nil {
		return err
	}
	for _, t := range c.allow.Targets {
		if t.VM != req.Target.VM {
			continue
		}
		call := func() fencebroker.Call {
			return fencebroker.Call{Target: t, Launch: req.Target.Launch, Request: d, Attempt: 1, Deadline: c.Clock.Now().Add(fencebroker.RPCBudget)}
		}
		armed := c.Host.ArmLaunch(ctx, call())
		if armed == nil {
			return nil
		}
		// It may have ended while it was watched.
		if o, err := c.Host.Observe(ctx, call()); err != nil || !o.Exited || !o.Continuous {
			return fmt.Errorf("nobody watches launch %v of %s, so a stop would prove nothing: %w", req.Target.Launch.Launch, t.Name, errors.Join(armed, err))
		}
	}
	return nil
}

func (c *client) RecordedStop(ctx context.Context, q codec.StopQuestion) ([]byte, error) {
	raw, err := c.broker.RecordedStop(ctx, q)
	switch {
	case err == nil:
	case errors.Is(err, fencebroker.ErrNotFound):
		return nil, fmt.Errorf("%w: %w", exclusion.ErrNotStopped, err)
	case errors.Is(err, fencebroker.ErrCollateral): // a person can still bring the inventory
		c.never = true
		return nil, c.later(err)
	default:
		c.wrong = true
	}
	return raw, err
}

func (c *client) Current(_ context.Context, vm record.UUID, l codec.NodeLaunch, g codec.GuardBinding) error {
	err := c.broker.Current(vm, l, g)
	c.wrong = err != nil
	return err
}
