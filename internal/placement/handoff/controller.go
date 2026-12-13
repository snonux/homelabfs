package handoff

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/transport"
)

var (
	// ErrEvidence reports an action defect: COMPLETE without evidence, or Lost
	// before any durable close. It is not retried.
	ErrEvidence = errors.New("handoff: action answered invalid evidence")
	// ErrClosed refuses CANCELED after phase 2's INTENT: rights are never
	// rolled back in place after a durable close.
	ErrClosed = errors.New("handoff: attempt is past its close intent")
	// ErrNotReconciled refuses CANCELED before the predecessor's gates and
	// authority are positively reconciled.
	ErrNotReconciled = errors.New("handoff: predecessor not reconciled")
	// ErrFallThrough reports an attempt whose transfer or continuity was
	// lost: it never reopens and waits to be superseded by crash recovery.
	ErrFallThrough = errors.New("handoff: attempt fell through to crash recovery")
	// ErrNotActive reports an attempt that already ended.
	ErrNotActive = errors.New("handoff: attempt ended")
	// ErrNotReady reports that phases 1-4 have not all completed.
	ErrNotReady = errors.New("handoff: install not complete")
)

// fallThroughPrefix marks the HOLD of a lost transfer or lost continuity.
// It is WAITING because no operator decision is needed, but the controller
// never retries the phase: only a superseding transition ends the attempt.
const fallThroughPrefix = "crash-recovery:"

// Failpoint suffixes, one set per phase (Points).
const (
	PointBeforeIntent  = "before-intent"
	PointAfterIntent   = "after-intent"
	PointAfterEffect   = "after-effect"
	PointAfterComplete = "after-complete"
)

// Points lists the 20 controller failpoints "<phase>.<point>".
func Points() []string {
	var out []string
	for _, p := range Phases {
		for _, s := range []string{PointBeforeIntent, PointAfterIntent, PointAfterEffect, PointAfterComplete} {
			out = append(out, p.String()+"."+s)
		}
	}
	return out
}

// Backoff bounds WAITING and action-error retries within one Run.
type Backoff struct {
	Initial, Max time.Duration
	Retries      int
}

// Config binds one Controller to one attempt log. Failpoint, when set, is
// called at every controller failpoint; a non-nil answer stops Run with it.
type Config struct {
	Log        *Log
	Reserver   Action
	Closer     Action
	Transferer Action
	Installer  Action
	Reopener   Action
	Reconciler Reconciler
	Clock      transport.Clock
	Backoff    Backoff
	Failpoint  func(point string) error
}

// Result is the attempt's ending.
type Result uint8

const (
	Active     Result = iota // running, held or fallen through
	Finished                 // FINISHED after reopen
	Canceled                 // CANCELED before close; predecessor resumed
	Superseded               // SUPERSEDED by a later reconciled transition
)

// Controller runs one cooperative handoff attempt (one per closure). Its
// decisions are serialized by its mutex.
type Controller struct {
	mu        sync.Mutex
	cfg       Config
	header    Header
	intents   map[Phase]bool
	completes map[Phase][]Hash
	reverify  []Phase
	cursor    int // index into Phases
	result    Result
	hold      Hold
	reason    string
	fallen    string
}

type failpointError struct{ err error }

func (e failpointError) Error() string { return e.err.Error() }
func (e failpointError) Unwrap() error { return e.err }

// New replays the log. Completed phases are re-verified before anything
// else runs; an ended or fallen-through log stays so.
func New(cfg Config) (*Controller, error) {
	if cfg.Log == nil || cfg.Reserver == nil || cfg.Closer == nil || cfg.Transferer == nil || cfg.Installer == nil || cfg.Reopener == nil ||
		cfg.Reconciler == nil || cfg.Clock == nil {
		return nil, errors.New("handoff: incomplete configuration")
	}
	if cfg.Backoff.Initial <= 0 || cfg.Backoff.Max < cfg.Backoff.Initial || cfg.Backoff.Retries < 0 {
		return nil, errors.New("handoff: invalid backoff")
	}
	c := &Controller{cfg: cfg, header: cfg.Log.Header(), intents: map[Phase]bool{}, completes: map[Phase][]Hash{}}
	for _, r := range cfg.Log.Records() {
		c.replay(r)
	}
	return c, nil
}

func (c *Controller) replay(r Record) {
	switch r.Type {
	case TypeIntent:
		c.intents[r.Phase] = true
	case TypeComplete:
		c.completes[r.Phase] = r.Evidence
		c.reverify = append(c.reverify, r.Phase)
		c.cursor = max(c.cursor, int(r.Phase))
	case TypeHold:
		if cause, ok := strings.CutPrefix(r.Reason, fallThroughPrefix); ok {
			c.fallen = cause
		}
	case TypeFinished:
		c.result = Finished
	case TypeCanceled:
		c.result = Canceled
	case TypeSuperseded:
		c.result = Superseded
	}
}

// Result returns the attempt's ending.
func (c *Controller) Result() Result {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.result
}

// Status returns the current projection.
func (c *Controller) Status() Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.status()
}

// ReopenAllowed is the successor's reopen guard: nil only while the attempt
// is active, has not fallen through, and phases 1-4 completed with verified
// evidence. A lost transfer or lost continuity answers ErrFallThrough.
func (c *Controller) ReopenAllowed() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.reopenAllowed()
}

func (c *Controller) reopenAllowed() error {
	switch {
	case c.result != Active && c.result != Finished:
		return ErrNotActive
	case c.fallen != "":
		return fmt.Errorf("%w: %s", ErrFallThrough, c.fallen)
	case len(c.reverify) > 0 || c.cursor < int(Install):
		return ErrNotReady
	}
	return nil
}

// Step makes at most one unit of progress: one re-verification or one
// phase run. An error leaves the log as it is; the same request is resent.
func (c *Controller) Step(ctx context.Context) (Status, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return c.status(), err
	}
	if c.result != Active || c.fallen != "" || c.hold == NeedsOperator || c.hold == Quarantined {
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
	if c.cursor == len(Phases) {
		if err := c.cfg.Log.commit(ctx, Record{Type: TypeFinished}); err != nil {
			return err
		}
		c.result = Finished
		return nil
	}
	return c.run(ctx, Phases[c.cursor])
}

// run executes one phase under the step rule: INTENT synced before the
// side effect, the identical request on every retry, COMPLETE only from
// stored and verified evidence.
func (c *Controller) run(ctx context.Context, p Phase) error {
	req := c.request(p)
	if err := c.failpoint(p, PointBeforeIntent); err != nil {
		return err
	}
	if !c.intents[p] {
		if err := c.cfg.Log.commit(ctx, Record{Type: TypeIntent, Phase: p}); err != nil {
			return err
		}
		c.intents[p] = true
	}
	if err := c.failpoint(p, PointAfterIntent); err != nil {
		return err
	}
	act := c.action(p)
	out, err := act.Perform(ctx, req)
	if err != nil {
		return fmt.Errorf("handoff: %s: %w", p, err)
	}
	if err := c.failpoint(p, PointAfterEffect); err != nil {
		return err
	}
	switch {
	case out.Superseded != nil:
		return c.supersede(ctx, *out.Superseded)
	case out.Lost != "" && p == Reserve:
		return fmt.Errorf("%w: %s: lost before any close", ErrEvidence, p)
	case out.Lost != "":
		return c.fallThrough(ctx, p, out.Lost)
	case out.Hold != Running:
		return c.holdPhase(ctx, p, out.Hold, out.Reason)
	case len(out.Evidence) == 0:
		return fmt.Errorf("%w: %s: no evidence", ErrEvidence, p)
	}
	return c.complete(ctx, p, req, out.Evidence)
}

func (c *Controller) complete(ctx context.Context, p Phase, req Request, bodies [][]byte) error {
	bodies = canonical(bodies)
	var hashes []Hash
	for _, b := range bodies {
		h, err := c.cfg.Log.putEvidence(ctx, b)
		if err != nil {
			return err
		}
		hashes = append(hashes, h)
	}
	ok, err := c.action(p).Verify(ctx, req, bodies)
	if err != nil {
		return fmt.Errorf("handoff: verify %s: %w", p, err)
	}
	if !ok {
		return c.holdPhase(ctx, p, Waiting, "evidence:"+p.String())
	}
	if c.cfg.Log.seq.held[p] && !c.cfg.Log.seq.resumed[p] {
		if err := c.cfg.Log.commit(ctx, Record{Type: TypeResume, Phase: p}); err != nil {
			return err
		}
	}
	if err := c.cfg.Log.commit(ctx, Record{Type: TypeComplete, Phase: p, Evidence: hashes}); err != nil {
		return err
	}
	c.completes[p] = hashes
	c.cursor++
	c.hold, c.reason = Running, ""
	return c.failpoint(p, PointAfterComplete)
}

// canonical orders evidence bodies by SHA-256 and drops duplicates: the
// order of the COMPLETE record, so a first verification and every
// re-verification see the same input.
func canonical(bodies [][]byte) [][]byte {
	type item struct {
		h Hash
		b []byte
	}
	var items []item
	for _, b := range bodies {
		items = append(items, item{sha256.Sum256(b), b})
	}
	slices.SortFunc(items, func(x, y item) int { return compareHash(x.h, y.h) })
	items = slices.CompactFunc(items, func(x, y item) bool { return x.h == y.h })
	out := make([][]byte, 0, len(items))
	for _, it := range items {
		out = append(out, it.b)
	}
	return out
}

// holdPhase enters a hold, written once per (phase, hold, reason).
func (c *Controller) holdPhase(ctx context.Context, p Phase, h Hold, reason string) error {
	if h > Quarantined || reason == "" || !printable(reason) || strings.HasPrefix(reason, fallThroughPrefix) {
		return fmt.Errorf("%w: hold %d %q", ErrEvidence, h, reason)
	}
	if !c.cfg.Log.seq.holds[holdKey{p, h, reason}] {
		if err := c.cfg.Log.commit(ctx, Record{Type: TypeHold, Phase: p, Hold: h, Reason: reason}); err != nil {
			return err
		}
	}
	c.hold, c.reason = h, reason
	return nil
}

// fallThrough records the lost transfer or continuity. Reopening is blocked
// for good; every evidence and resource is preserved.
func (c *Controller) fallThrough(ctx context.Context, p Phase, cause string) error {
	reason := fallThroughPrefix + cause
	if len(reason) > maxReason || !printable(cause) {
		return fmt.Errorf("%w: lost cause %q", ErrEvidence, cause)
	}
	if err := c.cfg.Log.commit(ctx, Record{Type: TypeHold, Phase: p, Hold: Waiting, Reason: reason}); err != nil {
		return err
	}
	c.fallen = cause
	return nil
}

// verifyRecorded re-verifies the oldest recorded COMPLETE from its kept
// bodies. A missing or failing body is QUARANTINED: it is never completion.
func (c *Controller) verifyRecorded(ctx context.Context) error {
	p := c.reverify[0]
	var bodies [][]byte
	for _, h := range c.completes[p] {
		b, err := c.cfg.Log.store.Evidence(ctx, c.cfg.Log.attempt, h)
		if err != nil {
			c.quarantine(p)
			return nil
		}
		bodies = append(bodies, b)
	}
	ok, err := c.action(p).Verify(ctx, c.request(p), bodies)
	if err != nil {
		return fmt.Errorf("handoff: re-verify %s: %w", p, err)
	}
	if !ok {
		c.quarantine(p)
		return nil
	}
	c.reverify = c.reverify[1:]
	return nil
}

// quarantine holds a completed phase whose evidence no longer verifies. No
// HOLD record is written (the phase is closed in the log); every restart
// re-verifies and re-derives the hold.
func (c *Controller) quarantine(p Phase) {
	c.hold, c.reason = Quarantined, "evidence:"+p.String()
}

// Cancel ends the attempt CANCELED and resumes the unchanged predecessor.
// It is refused after phase 2's INTENT (ErrClosed) and before the
// predecessor's gates and authority are positively reconciled.
func (c *Controller) Cancel(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case c.result != Active:
		return ErrNotActive
	case c.intents[Close]:
		return ErrClosed
	}
	ok, err := c.cfg.Reconciler.Reconcile(ctx, c.request(Reserve))
	if err != nil {
		return err
	}
	if !ok {
		return ErrNotReconciled
	}
	if err := c.cfg.Log.commit(ctx, Record{Type: TypeCanceled}); err != nil {
		return err
	}
	c.result = Canceled
	return nil
}

// Supersede ends the attempt SUPERSEDED by a strictly later reconciled
// transition, named by the SHA-256 of its ordinal-1 record (for a fallen-
// through attempt, the crash-recovery transition's).
func (c *Controller) Supersede(ctx context.Context, successor Hash) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.result != Active {
		return ErrNotActive
	}
	return c.supersede(ctx, successor)
}

func (c *Controller) supersede(ctx context.Context, successor Hash) error {
	if successor == (Hash{}) {
		return fmt.Errorf("%w: superseding record", ErrEvidence)
	}
	if err := c.cfg.Log.commit(ctx, Record{Type: TypeSuperseded, Evidence: []Hash{successor}}); err != nil {
		return err
	}
	c.result = Superseded
	return nil
}

func (c *Controller) request(p Phase) Request {
	return Request{Attempt: c.cfg.Log.Attempt(), Header: c.header, Phase: p}
}

func (c *Controller) action(p Phase) Action {
	switch p {
	case Reserve:
		return c.cfg.Reserver
	case Close:
		return c.cfg.Closer
	case Transfer:
		return c.cfg.Transferer
	case Install:
		return c.cfg.Installer
	}
	return c.cfg.Reopener
}

func (c *Controller) failpoint(p Phase, point string) error {
	if c.cfg.Failpoint == nil {
		return nil
	}
	if err := c.cfg.Failpoint(p.String() + "." + point); err != nil {
		return failpointError{err}
	}
	return nil
}

// Run steps until an ending, a fall-through, an operator hold, a failpoint,
// an action defect, or Backoff.Retries waits without progress.
func (c *Controller) Run(ctx context.Context) (Status, error) {
	retries, delay := 0, c.cfg.Backoff.Initial
	for {
		s, err := c.Step(ctx)
		var fp failpointError
		switch {
		case errors.As(err, &fp), errors.Is(err, ErrEvidence), ctx.Err() != nil:
			return s, err
		case c.Result() != Active || s.OperatorNeeded || s.State == "FALLTHROUGH":
			return s, err
		case err == nil && s.Hold == "":
			retries, delay = 0, c.cfg.Backoff.Initial
			continue
		}
		if retries >= c.cfg.Backoff.Retries {
			return s, err
		}
		retries++
		if werr := c.wait(ctx, delay); werr != nil {
			return s, werr
		}
		delay = min(2*delay, c.cfg.Backoff.Max)
	}
}

func (c *Controller) wait(ctx context.Context, d time.Duration) error {
	t := c.cfg.Clock.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C():
		return nil
	}
}
