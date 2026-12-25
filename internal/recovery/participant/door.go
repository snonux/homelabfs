package participant

// The one way to the steps of a node (T6 slice 6b, task ad5;
// docs/spec/Takeover/12-participant-messages.md, "The one door"). A Node has no exported
// constructor and no exported method, so no other package can ask one past its Door.

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"git.buetow.org/homelabfs/internal/journal/record"
)

var (
	// ErrEmergency: the node is in an emergency, or its gate denies all. Nothing was looked
	// at, or the answer is kept and not given.
	ErrEmergency = errors.New("participant: this node is in an emergency")
	// ErrInstalling: an install of an authority has the door shut. Nothing was looked at.
	ErrInstalling = errors.New("participant: an authority is being installed")
	// ErrNoSteps: this node has no steps to ask, as it has an authority or knows none.
	ErrNoSteps = errors.New("participant: this node has no takeover steps")
	// ErrAsked: the door cannot be shut or get other steps, since an ask is running.
	ErrAsked = errors.New("participant: a takeover step is being answered")
)

// Door hands asks to the steps of one node. It is made without any. Asks and Shut never
// wait for each other: whoever comes second is refused.
type Door struct {
	barred func() error
	askers askers
	use    sync.RWMutex // held for reading by a running ask, for writing by Shut
	node   *Node        // guarded by use; nil: no steps
	asked  struct {     // for a person only (trace.go)
		sync.Mutex
		by map[record.UUID]askNote
	}
}

// NewDoor needs barred, which tells why this node answers nothing now, or nil. It is asked
// up to three times for every ask, beside others, and must not wait. etcd tells whose an attempt is.
func NewDoor(barred func() error, etcd Attempts) (*Door, error) {
	if barred == nil {
		return nil, fmt.Errorf("%w: a door that knows of no emergency", ErrInvalid)
	}
	if etcd == nil {
		return nil, fmt.Errorf("%w: a door that asks nobody who may ask", ErrInvalid)
	}
	return &Door{barred: barred, askers: askers{etcd: etcd, known: map[record.UUID]*known{}}}, nil
}

// Ask answers one request with the exact bytes of its answer. A key that was answered gets
// the stored bytes, whichever launch made them, and has no effect; By names this launch in
// any case. A stored answer counts only while the promises that the attempt was given here
// are on disk. An error is no answer; what was stopped stays stopped, and the same request
// may be sent again. Ask waits for etcd and for admitted work, so ctx must end.
//
// from is the launch that sent this request, by its header, and not who opened the session. If it
// is not the controller of the attempt, nothing of this node is looked at, and Refused tells it no
// more than that it is refused.
func (d *Door) Ask(ctx context.Context, from record.Launch, r Request) (Response, error) {
	if err := r.check(); err != nil {
		return Response{}, err
	}
	if err := d.askers.right(ctx, from, r.Key.Attempt); err != nil {
		return Response{}, err
	}
	done := d.ask(r)
	resp, err := d.askShown(ctx, r)
	done(err)
	if err != nil {
		return Response{}, &shownError{err}
	}
	return resp, nil
}

func (d *Door) askShown(ctx context.Context, r Request) (Response, error) {
	if err := d.emergency(); err != nil {
		return Response{}, err
	}
	if !d.use.TryRLock() {
		return Response{}, ErrInstalling
	}
	defer d.use.RUnlock()
	if d.node == nil {
		return Response{}, ErrNoSteps
	}
	resp, err := d.node.handle(ctx, r, func(ctx context.Context, closures map[record.Hash]Closure) error {
		if err := d.askers.may(ctx, r, closures); err != nil {
			return err
		}
		return d.emergency() // etcd was read since
	})
	if barred := d.emergency(); barred != nil {
		return Response{}, barred
	}
	return resp, err
}

func (d *Door) emergency() error {
	if err := d.barred(); err != nil {
		return fmt.Errorf("%w: %w", ErrEmergency, err)
	}
	return nil
}

// Open puts the steps of cfg behind the door in place of those that it had; a cfg without
// closures leaves none. It stops the rights that a stored answer or the promise floor
// closed, so it comes before the first right admits anything. may has the last word while
// nothing can be installed or asked (C38); if it refuses, the door has no steps.
func (d *Door) Open(cfg Config, may func() error) error {
	if may == nil {
		return fmt.Errorf("%w: steps that nobody allowed", ErrInvalid)
	}
	if !d.use.TryLock() {
		return ErrAsked // its answer could be missed by the new steps
	}
	defer d.use.Unlock()
	var node *Node
	if len(cfg.Closures) > 0 {
		var err error
		if node, err = newNode(cfg); err != nil {
			return err
		}
	}
	d.node = nil
	if err := may(); err != nil {
		return err
	}
	d.node = node
	return nil
}

// Shut keeps every ask out until done is called, once. Then the steps are gone if an
// authority was installed, and there again if not. While an ask runs it is ErrAsked.
func (d *Door) Shut() (done func(installed bool), err error) {
	if !d.use.TryLock() {
		return nil, ErrAsked
	}
	return func(installed bool) {
		if installed {
			d.node = nil
		}
		d.use.Unlock()
	}, nil
}
