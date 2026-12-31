// Package brokerend ends what is open in the store of the fence broker: the first slice of the broker process that writes
// (docs/spec/Takeover/11-broker-process.md). It has no way to a guest: it submits nothing, grants nothing and revokes
// nothing, and what it gives the broker as executor, inventory and Authorizer refuses every call.
package brokerend

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// ErrRefused: a run did not start, or it stopped before everything was ended. What is open stays as it is.
var ErrRefused = errors.New("brokerend: refused")

// pace is the time between two calls of EndExpired.
const pace = 10 * time.Second

// Store is the locked store of the one broker, with its copy.
type Store interface {
	fencebroker.Store
	Close() error
}

// Run is one run. Every field is required.
type Run struct {
	Out io.Writer
	// Read reads the store without a lock: filestore.Read.
	Read func() (fencebroker.Reader, error)
	// Open takes the lock of the one broker, or fails: filestore.Open.
	Open func() (Store, error)
	// Key opens the attestation key. It is called under the lock, when nothing refuses any more.
	Key func() (ed25519.PrivateKey, error)
	// Synchronized is the kernel's word on the clock: Synchronized of this package.
	Synchronized func() error
	Clock        fencebroker.Clock
	Plans        []fencebroker.Plan
}

// end is a run under way.
type end struct {
	Run
	watch Watch
	none  none
}

// End does steps 1, 2 and 4 of the text and ends operations guest by guest until nothing is open that it can end. It ends
// what is over UNKNOWN, waits for what is not, and completes an exit whose proof is stored. A recorded exit without
// one, and every other operation with an obstacle, it leaves alone and names. If there is nothing that it can
// end, it takes no lock. Nil means that nothing is open and nothing is wrong.
func (r Run) End(ctx context.Context) error {
	e := &end{Run: r, watch: Watch{Synchronized: r.Synchronized, Clock: r.Clock, Plans: r.Plans}}
	s, err := r.Read()
	if err != nil {
		return refusal(err)
	}
	found, err := e.watch.Look(s)
	if err != nil {
		return err
	}
	if len(found.Can) == 0 {
		return e.rest(found)
	}
	return e.locked(ctx)
}

// rest is the end of a run that can end nothing more.
func (e *end) rest(found Sight) error {
	if len(found.Stays) == 0 {
		return e.say("nothing is open")
	}
	return refusal(errors.Join(found.Stays...))
}

func (e *end) locked(ctx context.Context) (retErr error) {
	s, err := e.Open()
	if err != nil {
		return refusal(err)
	}
	defer func() { retErr = errors.Join(retErr, s.Close()) }()
	found, err := e.watch.Look(s) // it may have changed, and the clock too
	if err != nil {
		return err
	}
	if len(found.Can) == 0 {
		return e.rest(found)
	}
	b, err := e.broker(s)
	if err != nil {
		return err
	}
	for {
		if err := e.round(ctx, s, b, found.Can); err != nil {
			return err
		}
		if found, err = e.watch.Look(s); err != nil {
			return err
		}
		if len(found.Can) == 0 {
			return e.rest(found)
		}
		if err := e.say("%d open and not over; every launch of the three guests is refused meanwhile", len(found.Can)); err != nil {
			return err
		}
		if err := e.Clock.Sleep(ctx, pace); err != nil {
			return errors.Join(fmt.Errorf("stopped with %d open, the next run goes on: %w", len(found.Can), err), errors.Join(found.Stays...))
		}
		// Not one round without a look before it: the clock or the store may have changed.
		if found, err = e.watch.Look(s); err != nil {
			return err
		}
		if len(found.Can) == 0 {
			return e.rest(found)
		}
	}
}

// round has the broker end what is over of the guests of can, and of no other one, and says what ended, also if something failed
// or the clock went back meanwhile. A guest that failed is left alone from then on. The error is for the whole run.
func (e *end) round(ctx context.Context, s Store, b *fencebroker.Broker, can []fencebroker.OpenOperation) error {
	for _, o := range can {
		vm := o.Target.VM
		if e.watch.Failed(vm) != nil {
			continue // its other operation failed just now
		}
		err := b.EndExpiredOf(ctx, vm)
		said := e.ended(s, o)
		if e.none.asked > 0 {
			return errors.Join(said, err, fmt.Errorf("%w: the broker asked for a guest, an inventory or an Authorizer", ErrRefused))
		}
		if said != nil {
			return errors.Join(said, err)
		}
		if err != nil {
			e.watch.Fail(vm, err)
		}
	}
	return nil
}

// ended says how o ended, if it did, as its state in the store has it.
func (e *end) ended(s Store, o fencebroker.OpenOperation) error {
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

func (e *end) say(format string, a ...any) error {
	_, err := fmt.Fprintf(e.Out, format+"\n", a...)
	return err
}

// broker makes the one broker of this run. The host's boot is asked only by Observe, which cannot answer here, so
// it gets a name that is no host's.
func (e *end) broker(s Store) (*fencebroker.Broker, error) {
	return without(s, e.Clock, e.Key, e.Plans, &e.none)
}

func without(s Store, clock fencebroker.Clock, open func() (ed25519.PrivateKey, error), plans []fencebroker.Plan, n *none) (*fencebroker.Broker, error) {
	key, err := open()
	if err != nil {
		return nil, err
	}
	host, boot, err := twoUUIDs()
	if err != nil {
		return nil, err
	}
	return fencebroker.New(fencebroker.Config{Profile: fencebroker.ProfileNative, Store: s, Executor: n, Collateral: n, Authorizer: n,
		Clock: clock, Key: key, HostBoot: host, Boot: boot, Plans: plans})
}

// Idle is a broker for a grant: it can neither stop a guest nor look at one, and it has no inventory and no Authorizer. plans are those of Nobodys.
func Idle(s Store, clock fencebroker.Clock, key func() (ed25519.PrivateKey, error), plans []fencebroker.Plan) (*fencebroker.Broker, error) {
	return without(s, clock, key, plans, &none{})
}

// Nobodys is a plan for a broker that takes no request, as none starts without one: that of a run which is drawn here, so nobody can ask for it.
func Nobodys(allow codec.Allowlist) ([]fencebroker.Plan, error) {
	run, recovery, err := twoUUIDs()
	if err != nil || len(allow.Targets) == 0 {
		return nil, errors.Join(errors.New("plans: no guest is enrolled"), err)
	}
	of := []fencebroker.PlanTarget{{VM: allow.Targets[0].VM, Collateral: []fencebroker.Role{{Kind: fencebroker.RoleReplica, Subject: recovery}}}}
	_, sum, err := EncodePlan(run, recovery, of)
	return []fencebroker.Plan{{Run: run, Recovery: recovery, Form: codec.Form1, PlanSHA256: sum, Targets: of}}, err
}

func twoUUIDs() (a, b record.UUID, err error) {
	for _, u := range []*record.UUID{&a, &b} {
		if _, err := rand.Read(u[:]); err != nil {
			return a, b, err
		}
		u[6], u[8] = u[6]&0x0f|0x40, u[8]&0x3f|0x80
	}
	return a, b, nil
}

// none is the executor, the inventory and the Authorizer of this command.
type none struct{ asked int }

func (n *none) refuse() error {
	n.asked++
	return fmt.Errorf("%w: this command has no executor, no inventory and no Authorizer", ErrRefused)
}

func (n *none) Stop(context.Context, fencebroker.Call) error { return n.refuse() }
func (n *none) Observe(context.Context, fencebroker.Call) (fencebroker.Observation, error) {
	return fencebroker.Observation{}, n.refuse()
}
func (n *none) Roles(context.Context, codec.Allowlist, codec.EnrolledTarget, codec.Request) (fencebroker.Found, error) {
	return fencebroker.Found{}, n.refuse()
}
func (n *none) Present(context.Context, codec.Allowlist, codec.EnrolledTarget, record.UUID) ([]codec.GuestViews, string, error) {
	return nil, "", n.refuse()
}
func (n *none) Authorize(context.Context, codec.Request) (string, error) { return "", n.refuse() }
