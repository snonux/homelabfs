package origin

import (
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// The right to choose (T6 slice 6e, task ad5;
// docs/spec/Takeover/14-the-rights-of-a-serving-node.md). A takeover stops it for good.

// ErrStopped reports, beside ErrBlocked, that a takeover stopped this origin's right. What it
// chose before counts; nothing is chosen, and nothing is said to be done, from then on.
var ErrStopped = errors.New("origin: the right to choose is stopped")

// Right is this origin's choice right under its authority. *fence.Participant satisfies it.
type Right interface {
	// Admit takes the right for one step, until done is called, or says that it is gone. It
	// waits for nothing and takes no lock that is held while the origin is called.
	Admit() (done func(), err error)
	// Stopped is closed when the right is stopped.
	Stopped() <-chan struct{}
}

// enter takes the right for whatever a handler does until it calls leave. Without it place
// writes nothing but a DECLINE, and maybeReply says nothing. The caller holds mu, and leaves
// before it gives mu back.
func (o *Origin) enter() (leave func(), err error) {
	if o.blocked != nil {
		return nil, o.blocked
	}
	done, err := o.admit()
	if err != nil {
		return nil, err
	}
	o.entered = true
	return func() { o.entered = false; done() }, nil
}

// admit takes the right until done is called. If it is gone, that gates the origin for good.
func (o *Origin) admit() (done func(), err error) {
	if o.cfg.Right == nil {
		return func() {}, nil
	}
	if done, err = o.cfg.Right.Admit(); err != nil {
		o.stop(err)
		return nil, o.blocked
	}
	return done, nil
}

// stop gates the origin for good because its right is gone, and wakes everybody who waits.
// Another reason that gates it already stays, unless Return could lift it.
func (o *Origin) stop(why error) {
	o.gate(fmt.Errorf("%w: %w: %w", ErrBlocked, ErrStopped, why))
	for _, op := range o.ops {
		if !op.finished {
			op.halted = true
			op.finish()
		}
	}
}

var errStop = errors.New("a takeover step asked for it")

// Stop gates the origin for good, as a stop of its right does, and wakes everybody who
// waits: they hear ErrStopped. It is for an origin whose sequencer is the same node and
// lost its right as the sequencer: no slot of this origin ends any more under the
// authority, whatever the origin may still choose (part 8 of the transactions, item 6,
// K1). It writes nothing; a DECLINE stays allowed, as behind a stop of the right.
func (o *Origin) Stop(why error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.stop(why)
}

// stopping is closed once the right is stopped. Without a right it never is.
func (o *Origin) stopping() <-chan struct{} {
	if o.cfg.Right == nil {
		return nil
	}
	return o.cfg.Right.Stopped()
}

// barsDecline is what gates the origin, but for a stopped right: a DECLINE only rules a
// COMMIT out. Whatever else gates it bars one beside a stop too, before it or after it (C47).
func (o *Origin) barsDecline() error { return o.bars }

// mayWrite refuses a frame of a caller that did not enter, whether the origin has a Right
// or not, so that no path can forget it.
func (o *Origin) mayWrite(payload any) error {
	if c, ok := payload.(record.OriginChoice); o.entered || ok && c.Choice == choiceDecline {
		return nil
	}
	return refused("a %T without the right to choose", payload)
}
