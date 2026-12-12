package transition

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

// ErrEvidence reports an action that answered COMPLETE evidence outside the
// step's classes. It is an action defect, not a hold, and is not retried.
var ErrEvidence = errors.New("transition: evidence outside the step's classes")

const reasonPartnerSteps = "partner-steps"

// Backoff bounds WAITING and transport retries within one Run: the delay
// doubles from Initial up to Max, and Run returns after Retries waits
// without progress. The next Run starts again from Initial.
type Backoff struct {
	Initial, Max time.Duration
	Retries      int
}

// Config binds one Controller to one attempt log. Failpoint, when set, is
// called at every controller failpoint name (RC13); a non-nil answer stops
// Run at once with that error.
type Config struct {
	Log          *Log
	Discoverer   Discoverer
	Closer       Closer
	Surveyor     Surveyor
	Selector     Selector
	Materializer Materializer
	Installer    Installer
	Clock        transport.Clock
	Backoff      Backoff
	Failpoint    func(point string) error
}

// slot is one step instance; instance is zero for a central step.
type slot struct {
	code     uint16
	instance record.UUID
}

type holdKey struct {
	slot
	hold   Hold
	reason string
}

// Controller runs one attempt. All decisions of the attempt are serialized
// by its mutex; the store serializes ownership of the closure's volumes.
type Controller struct {
	mu        sync.Mutex
	cfg       Config
	header    AttemptHeader
	intents   map[slot]bool
	completes map[slot][]Evidence
	holds     map[holdKey]bool
	held      map[slot]bool
	resumed   map[slot]bool
	reverify  []slot
	cursor    int
	result    Result
	hold      Hold
	reason    string
	source    *record.Launch
	bytes     *uint64
}

type failpointError struct{ err error }

func (e failpointError) Error() string { return e.err.Error() }
func (e failpointError) Unwrap() error { return e.err }

// New replays the log. Completed steps are re-verified before anything else
// runs; a terminal log stays terminal.
func New(cfg Config) (*Controller, error) {
	if cfg.Log == nil || cfg.Discoverer == nil || cfg.Closer == nil || cfg.Surveyor == nil || cfg.Selector == nil ||
		cfg.Materializer == nil || cfg.Installer == nil || cfg.Clock == nil {
		return nil, errors.New("transition: incomplete configuration")
	}
	if cfg.Backoff.Initial <= 0 || cfg.Backoff.Max < cfg.Backoff.Initial || cfg.Backoff.Retries < 0 {
		return nil, errors.New("transition: invalid backoff")
	}
	c := &Controller{cfg: cfg, header: cfg.Log.Header(), intents: map[slot]bool{}, completes: map[slot][]Evidence{},
		holds: map[holdKey]bool{}, held: map[slot]bool{}, resumed: map[slot]bool{}}
	for _, r := range cfg.Log.Records() {
		c.replay(r)
	}
	return c, nil
}

func (c *Controller) replay(r Record) {
	s := slot{code: r.Step}
	if r.Instance != nil {
		s.instance = *r.Instance
	}
	switch r.Type {
	case TypeIntent:
		c.intents[s] = true
	case TypeComplete:
		c.completes[s] = r.Evidence
		c.reverify = append(c.reverify, s)
	case TypeHold:
		c.holds[holdKey{s, r.Hold, r.Reason}], c.held[s] = true, true
	case TypeResume:
		c.resumed[s] = true
	case TypeFinished:
		c.result, c.cursor = Finished, len(Steps)
	case TypeSuperseded:
		c.result = Superseded
	}
}

// Status returns the current admin projection.
func (c *Controller) Status() Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.status()
}

// Result returns the attempt's terminal state.
func (c *Controller) Result() Result {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.result
}

// Step makes at most one unit of progress: one re-verification, one step
// instance, or one move to the next step. A hold is reported in the status;
// an error leaves the log as it is and the same request is resent later.
func (c *Controller) Step(ctx context.Context) (Status, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return c.status(), err
	}
	if c.result != Active || c.hold == NeedsOperator || c.hold == Quarantined {
		return c.status(), nil
	}
	err := c.step(ctx)
	if errors.Is(err, ErrLogFull) {
		c.hold, c.reason, err = NeedsOperator, "step-log-full", nil
	}
	return c.status(), err
}

func (c *Controller) step(ctx context.Context) error {
	if len(c.reverify) > 0 {
		return c.verifyRecorded(ctx)
	}
	if c.cursor == len(Steps) {
		return c.finish(ctx)
	}
	st := Steps[c.cursor]
	if c.header.Trigger == TriggerPartner && st.Code != Steps[0].Code {
		// RC02b has not defined the PARTNER steps: fail closed before D2.
		return c.holdSlot(ctx, slot{code: st.Code}, Waiting, reasonPartnerSteps)
	}
	if !st.Participant {
		if _, done := c.completes[slot{code: st.Code}]; done {
			c.next()
			return nil
		}
		return c.run(ctx, st, nil)
	}
	parts, err := c.participants(ctx, st)
	if err != nil {
		return err
	}
	for _, p := range parts {
		if _, done := c.completes[slot{st.Code, p}]; !done {
			return c.run(ctx, st, &p)
		}
	}
	c.next()
	return nil
}

func (c *Controller) next() {
	c.cursor++
	c.hold, c.reason, c.source, c.bytes = Running, "", nil, nil
}

func (c *Controller) finish(ctx context.Context) error {
	if err := c.cfg.Log.append(ctx, Record{Type: TypeFinished}); err != nil {
		return err
	}
	c.result = Finished
	return nil
}

func (c *Controller) supersede(ctx context.Context) error {
	if err := c.cfg.Log.append(ctx, Record{Type: TypeSuperseded}); err != nil {
		return err
	}
	c.result = Superseded
	return nil
}

func (c *Controller) action(p Phase) Action {
	switch p {
	case Discovered:
		return c.cfg.Discoverer
	case Closing:
		return c.cfg.Closer
	case Surveying:
		return c.cfg.Surveyor
	case Selecting:
		return c.cfg.Selector
	case Materializing:
		return c.cfg.Materializer
	default:
		return c.cfg.Installer
	}
}

func (c *Controller) request(st Step, instance *record.UUID) Request {
	r := Request{Attempt: c.cfg.Log.Attempt(), Header: c.header, Step: st}
	if instance != nil {
		id := *instance
		r.Instance = &id
	}
	return r
}

// participants returns the sorted, distinct, valid instances of a step.
func (c *Controller) participants(ctx context.Context, st Step) ([]record.UUID, error) {
	parts, err := c.action(st.Phase()).Participants(ctx, c.request(st, nil))
	if err != nil {
		return nil, err
	}
	out := slices.Clone(parts)
	slices.SortFunc(out, func(a, b record.UUID) int { return bytes.Compare(a[:], b[:]) })
	out = slices.Compact(out)
	if slices.Contains(out, record.UUID{}) {
		return nil, fmt.Errorf("transition: %s: invalid participant", st.ID)
	}
	return out, nil
}

func (c *Controller) failpoint(st Step, point string) error {
	if c.cfg.Failpoint == nil {
		return nil
	}
	if err := c.cfg.Failpoint(st.ID + "." + point); err != nil {
		return failpointError{err}
	}
	return nil
}
