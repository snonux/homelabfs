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
	// ErrNoSteps: this node has no steps to ask: it knows no authority, or cannot say what it wrote
	// under the one that it has.
	ErrNoSteps = errors.New("participant: this node has no takeover steps")
	// ErrServed: this launch serves under that authority, or did. It keeps no promise about it, so it
	// answers neither C1 nor C2, before slice 6i-6.
	ErrServed = errors.New("participant: this launch serves under the predecessor, or did")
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
	place place
	// Whoever has the place reads and changes these three.
	node   *Node                // nil: no steps
	next   *Node                // that the install brings along which has the door shut (Next)
	served map[record.Hash]bool // for the life of the launch (Served)
	asked  struct {             // for a person only (trace.go)
		sync.Mutex
		by map[record.UUID]askNote
	}
}

// NewDoor needs barred, which tells why this node answers nothing now, or nil. It is asked
// up to three times for every ask, beside others, and must not wait. etcd tells whose an attempt is.
// limit is the time of one ask, by the monotonic clock: two thirds of the transport's read timeout.
// An install that waits goes first for as long, unless KeepMarks says longer.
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
	d := &Door{barred: barred, limit: limit, served: map[record.Hash]bool{}}
	d.askers = askers{etcd: etcd, known: map[record.UUID]*known{}, looking: map[record.UUID]bool{}, last: d.last()}
	d.place.marks, d.place.markFor = map[waiter]mark{}, limit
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
// The bytes of r are the caller's again as soon as Ask returns (C77).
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
	since := done(err)
	if err != nil {
		return Response{}, &shownError{err, since}
	}
	return resp, nil
}

// askWithin has the step run by itself and waits for it no longer than its time.
func (d *Door) askWithin(ctx context.Context, r Request) (Response, error) {
	r, err := r.own() // the caller may be gone, and use its bytes again, before the step ends
	if err != nil {
		return Response{}, err
	}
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
	leave, err := d.place.enter(r.Key)
	if err != nil {
		return Response{}, err
	}
	defer leave()
	if d.node == nil {
		return Response{}, ErrNoSteps
	}
	// The header is compared here, where only the controller gets.
	if c, knows := d.node.closures[r.Closes[0].Predecessor]; knows && r.Closure != (record.UUID{}) && r.Closure != c.Authority.Closure {
		return Response{}, fmt.Errorf("%w: a header with closure %v, and the predecessor is of %v", ErrInvalid, r.Closure, c.Authority.Closure)
	}
	var resp Response
	if err = d.mayAnswer(r); err == nil {
		resp, err = d.node.handle(ctx, r, func(ctx context.Context, closures map[record.Hash]Closure) error {
			if err := d.askers.may(ctx, r, closures); err != nil {
				return err
			}
			return d.emergency() // etcd was read since
		})
	}
	if barred := d.emergency(); barred != nil {
		return Response{}, barred
	}
	if err == nil && ctx.Err() != nil { // it is stored, and the repeat gets it
		return Response{}, fmt.Errorf("%w: %w", errOver, ctx.Err())
	}
	return resp, err
}

// mayAnswer refuses C1 and C2 about an authority that this launch served under (C70): a promise closes the
// node for good, and only C2 closes a right that granted. D3 and D4 stop the very rights that the roles have,
// so they say the same there as at a held node. An authority that the steps do not know is theirs to refuse.
func (d *Door) mayAnswer(r Request) error {
	if !hasPromise(r.Key.Code) {
		return nil
	}
	for _, c := range r.Closes {
		if _, knows := d.node.closures[c.Predecessor]; knows && d.served[c.Predecessor] {
			return fmt.Errorf("%w: %x", ErrServed, c.Predecessor[:8])
		}
	}
	return nil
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
// nothing can be installed or asked (C38); if it refuses, the door keeps what it had, which can be
// the steps that an install brought along.
func (d *Door) Open(cfg Config, may func() error) error {
	if may == nil {
		return fmt.Errorf("%w: steps that nobody allowed", ErrInvalid)
	}
	if err := d.place.shut(waiter{}); err != nil {
		return err // an answer could be missed by the new steps
	}
	defer d.place.leave()
	node, err := stepsOf(cfg)
	if err != nil {
		return err
	}
	if err := may(); err != nil {
		return err
	}
	d.node = node
	return nil
}

// stepsOf is nil for a cfg without closures.
func stepsOf(cfg Config) (*Node, error) {
	if len(cfg.Closures) == 0 {
		return nil, nil
	}
	return newNode(cfg)
}

// Next makes the steps that an install brings along, as Open does. Only the install that has the door
// shut calls it, before it changes anything. They come behind the door with done(true).
func (d *Door) Next(cfg Config) error {
	if !d.place.installs() {
		return fmt.Errorf("%w: steps of an install that is not at the door", ErrInvalid)
	}
	node, err := stepsOf(cfg)
	d.next = node
	return err
}

// Served says that a role of this launch was built on authority. Only the install that has the door shut
// calls it. From then on this launch answers no C1 and no C2 about it, also if that install fails.
func (d *Door) Served(authority record.Hash) { d.served[authority] = true }

// Shut keeps every ask out until done is called, once. If an authority was installed, the door then has the
// steps of Next, or none without it; if not, those of before are there again. It never waits. While an ask runs it is ErrAsked, and the install
// of by goes before every new ask from then on: until its next try had its turn, whatever became of
// it, until GiveUp, or until nobody repeated it for a while. A zero by is an install that has no
// chance or is not tried again. While another install is here it is ErrOtherInstall, without a mark.
func (d *Door) Shut(by record.Hash) (done func(installed bool), err error) {
	return d.shut(waiter{by, false})
}

// ShutOwn is Shut for the node's own try, which has a mark of its own beside that of another install of the
// same authority (C80).
func (d *Door) ShutOwn(by record.Hash) (done func(installed bool), err error) {
	return d.shut(waiter{by, true})
}

func (d *Door) shut(w waiter) (done func(installed bool), err error) {
	if err := d.place.shut(w); err != nil {
		return nil, err
	}
	return func(installed bool) {
		if installed {
			d.node = d.next
			d.place.forget() // whoever waits for another install comes again
		}
		d.next = nil
		d.place.leave()
	}, nil
}

// KeepMarks says how long an install that waits goes first after its last try, if that is longer than
// one ask: twice the pause between two tries. It comes before the first ask.
func (d *Door) KeepMarks(atLeast time.Duration) { d.place.markFor = max(d.place.markFor, atLeast) }
