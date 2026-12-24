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
	last  time.Time // the latest time that this run saw
	names map[record.UUID]string
	none  none
}

// End does steps 1, 2 and 4 of the text and calls EndExpired until nothing is open. It ends what is over UNKNOWN, waits
// for what is not, and completes an exit whose proof is stored. At a recorded exit without one it refuses,
// before the lock and again under it. Nil means that nothing is open.
func (r Run) End(ctx context.Context) error {
	e := &end{Run: r, names: map[record.UUID]string{}}
	s, err := r.Read()
	if err != nil {
		return refusal(err)
	}
	open, err := e.look(s)
	if err != nil {
		return err
	}
	if len(open) == 0 {
		return e.say("nothing is open")
	}
	return e.locked(ctx)
}

func (e *end) locked(ctx context.Context) (retErr error) {
	s, err := e.Open()
	if err != nil {
		return refusal(err)
	}
	defer func() { retErr = errors.Join(retErr, s.Close()) }()
	open, err := e.look(s) // it may have changed, and the clock too
	if err != nil {
		return err
	}
	if len(open) == 0 {
		return e.say("nothing is open any more")
	}
	b, err := e.broker(s)
	if err != nil {
		return err
	}
	for {
		if open, err = e.round(ctx, s, b, open); err != nil || len(open) == 0 {
			return err
		}
		if err := e.say("%d open and not over; every launch of the three guests is refused meanwhile", len(open)); err != nil {
			return err
		}
		if err := e.Clock.Sleep(ctx, pace); err != nil {
			return fmt.Errorf("stopped with %d open, the next run goes on: %w", len(open), err)
		}
		// Not one call of EndExpired without a look before it: the clock or the store may have changed.
		if open, err = e.look(s); err != nil {
			return err
		}
	}
}

// round calls EndExpired once and returns what is still open.
func (e *end) round(ctx context.Context, s Store, b *fencebroker.Broker, before []fencebroker.OpenOperation) ([]fencebroker.OpenOperation, error) {
	failed := b.EndExpired(ctx)
	if e.none.asked > 0 {
		failed = errors.Join(failed, fmt.Errorf("%w: the broker asked for a guest, an inventory or an Authorizer", ErrRefused))
	}
	open, err := e.look(s)
	if err = errors.Join(failed, err); err != nil {
		return nil, err
	}
	still := map[record.Hash]bool{}
	for _, o := range open {
		still[o.Request] = true
	}
	for _, o := range before {
		if still[o.Request] {
			continue
		}
		how := "UNKNOWN"
		if o.Exit {
			how = "COMPLETED"
		}
		if err := e.say("%s operation %x of run %v ended %s", e.names[o.Target.VM], o.Request[:8], o.Run, how); err != nil {
			return nil, err
		}
	}
	return open, nil
}

func (e *end) say(format string, a ...any) error {
	_, err := fmt.Fprintf(e.Out, format+"\n", a...)
	return err
}

// broker makes the one broker of this run. The host's boot is asked only by Observe, which cannot answer here, so
// it gets a name that is no host's.
func (e *end) broker(s Store) (*fencebroker.Broker, error) {
	key, err := e.Key()
	if err != nil {
		return nil, err
	}
	host, boot, err := twoUUIDs()
	if err != nil {
		return nil, err
	}
	return fencebroker.New(fencebroker.Config{Profile: fencebroker.ProfileNative, Store: s, Executor: &e.none, Collateral: &e.none, Authorizer: &e.none,
		Clock: e.Clock, Key: key, HostBoot: host, Boot: boot, Plans: e.Plans})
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
