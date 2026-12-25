package participant

// The one way to the steps of a node (T6 slice 6b, task ad5;
// docs/spec/Takeover/12-participant-messages.md, "The one door"). A Node has no exported
// constructor and no exported method, so no other package can ask one past its Door.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/transition"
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
	// ErrHangs: a step still ran a whole ask after it was told that its time is over, so it is at
	// a disk that does not return. Nothing that the step uses may be closed.
	ErrHangs = errors.New("participant: a takeover step does not end")

	errOver = errors.New("participant: the time of this ask is over")
	errEnds = errors.New("participant: this daemon ends")
)

// Door hands asks to the steps of one node. It is made without any. Asks and Shut never
// wait for each other: whoever comes second is refused.
type Door struct {
	barred func() error
	askers askers
	limit  time.Duration // of one ask
	life   struct {      // of the steps that run, also of those that nobody waits for any more
		sync.Mutex
		over  context.Context // ends with the daemon
		end   context.CancelFunc
		steps map[*transition.Key]bool
		idle  chan struct{} // closed when the last one ends, if End waits
	}
	use   sync.RWMutex // held for reading by a running step, for writing by Shut
	node  *Node        // guarded by use; nil: no steps
	asked struct {     // for a person only (trace.go)
		sync.Mutex
		by map[record.UUID]askNote
	}
}

// NewDoor needs barred, which tells why this node answers nothing now, or nil. It is asked
// up to three times for every ask, beside others, and must not wait. etcd tells whose an attempt is.
// limit is the time of one ask, by the monotonic clock: two thirds of the transport's read timeout.
func NewDoor(barred func() error, etcd Attempts, limit time.Duration) (*Door, error) {
	if barred == nil {
		return nil, fmt.Errorf("%w: a door that knows of no emergency", ErrInvalid)
	}
	if etcd == nil {
		return nil, fmt.Errorf("%w: a door that asks nobody who may ask", ErrInvalid)
	}
	if limit <= 0 {
		return nil, fmt.Errorf("%w: a door whose asks have no end", ErrInvalid)
	}
	d := &Door{barred: barred, limit: limit}
	d.askers = askers{etcd: etcd, known: map[record.UUID]*known{}, looking: map[record.UUID]bool{}, last: d.last()}
	d.life.over, d.life.end = context.WithCancel(context.Background())
	d.life.steps = map[*transition.Key]bool{}
	return d, nil
}

// last is the part of an ask in which nothing may begin any more: the waits are over, and whoever
// asked waits only for the words of what gave up.
func (d *Door) last() time.Duration { return d.limit / 100 }

// Ask answers one request with the exact bytes of its answer. A key that was answered gets
// the stored bytes, whichever launch made them, and has no effect; By names this launch in
// any case. A stored answer counts only while the promises that the attempt was given here
// are on disk. An error is no answer; what was stopped stays stopped, and the same request
// may be sent again.
//
// Ask returns within the time of one ask, or a hundredth of it after the end of ctx, whatever etcd
// and the disk do. Then its step has begun nothing, or gives up each wait that can be given up. A
// call to the disk that began goes on, and the step keeps its place and the door until it has ended.
//
// from is the launch that sent this request, by its header, and not who opened the session. If it
// is not the controller of the attempt, nothing of this node is looked at, and Refused tells it no
// more than that it is refused.
func (d *Door) Ask(ctx context.Context, from record.Launch, r Request) (Response, error) {
	if err := r.check(); err != nil {
		return Response{}, err
	}
	if d.life.over.Err() != nil {
		return Response{}, fmt.Errorf("%w: %w", ErrNotYet, errEnds)
	}
	ctx, end := context.WithTimeout(ctx, d.limit-d.last())
	defer end()
	defer context.AfterFunc(d.life.over, end)()
	if err := d.askers.right(ctx, from, r.Key.Attempt); err != nil {
		return Response{}, err
	}
	done := d.ask(r)
	resp, err := d.askWithin(ctx, r)
	done(err)
	if err != nil {
		return Response{}, &shownError{err}
	}
	return resp, nil
}

// askWithin has the step run by itself and waits for it no longer than its time.
func (d *Door) askWithin(ctx context.Context, r Request) (Response, error) {
	ended, err := d.begin(r)
	if err != nil {
		return Response{}, err
	}
	type result struct {
		resp Response
		err  error
	}
	came := make(chan result, 1)
	go func() {
		resp, err := d.askShown(ctx, r)
		ended() // before anybody hears of it
		came <- result{resp, err}
	}()
	got, ok := await(ctx, d.last(), came)
	if !ok {
		return Response{}, fmt.Errorf("%w, and the step still runs: %w", errOver, ctx.Err())
	}
	return got.resp, got.err
}

// await waits for what comes until ctx ends, and then for its last words.
func await[T any](ctx context.Context, last time.Duration, came <-chan T) (got T, ok bool) {
	select {
	case got = <-came:
		return got, true
	case <-ctx.Done():
	}
	t := time.NewTimer(last)
	defer t.Stop()
	select {
	case got = <-came:
		return got, true
	case <-t.C:
		return got, false
	}
}

// begin counts a step until ended is called, or refuses it at the end of the daemon.
func (d *Door) begin(r Request) (ended func(), err error) {
	d.life.Lock()
	defer d.life.Unlock()
	if d.life.over.Err() != nil {
		return nil, fmt.Errorf("%w: %w", ErrBusy, errEnds)
	}
	step := &r.Key
	d.life.steps[step] = true
	return func() {
		d.life.Lock()
		defer d.life.Unlock()
		if delete(d.life.steps, step); len(d.life.steps) == 0 && d.life.idle != nil {
			close(d.life.idle)
			d.life.idle = nil
		}
	}, nil
}

// End is the end of the daemon. It shuts the door to every ask for good, tells the steps that run
// that their time is over, and waits for them, but no longer than the time of one ask. If it is an
// ErrHangs, the caller closes nothing that a step uses and ends the process (C68).
func (d *Door) End() error {
	d.life.Lock()
	d.life.end()
	if len(d.life.steps) == 0 {
		d.life.Unlock()
		return nil
	}
	if d.life.idle == nil {
		d.life.idle = make(chan struct{})
	}
	idle := d.life.idle
	d.life.Unlock()
	t := time.NewTimer(d.limit)
	defer t.Stop()
	select {
	case <-idle:
		return nil
	case <-t.C:
	}
	d.life.Lock()
	defer d.life.Unlock()
	if len(d.life.steps) == 0 {
		return nil
	}
	var at []string
	for k := range d.life.steps {
		at = append(at, fmt.Sprintf("step %d of attempt %v", k.Code, k.Attempt))
	}
	slices.Sort(at)
	return fmt.Errorf("%w: %s", ErrHangs, strings.Join(at, ", "))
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
	if err == nil && ctx.Err() != nil { // it is stored, and the repeat gets it
		return Response{}, fmt.Errorf("%w: %w", errOver, ctx.Err())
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
