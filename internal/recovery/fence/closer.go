package fence

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// State is one inventory domain's close state.
type State uint8

const (
	// Open: no close request was sent yet.
	Open State = iota + 1
	// Closing: a close request was sent; no positive answer yet.
	Closing
	// Closed: a FENCE_COMPLETED record holds positive evidence.
	Closed
	// Unknown: silence, a timeout, a dead socket or a stop whose result is
	// unknown. Never a close; later positive evidence still closes it.
	Unknown
)

var stateNames = map[State]string{Open: "OPEN", Closing: "CLOSING", Closed: "CLOSED", Unknown: "UNKNOWN"}

func (s State) String() string { return stateNames[s] }

// Method is how a domain was closed.
type Method uint8

const (
	// Cooperative: CLOSED(P) from the domain after its synced floor, or from a later launch of the same node for one that is over
	// (docs/spec/Takeover/21-a-node-that-comes-back.md, "A daemon that was started again in its guest").
	Cooperative Method = iota + 1
	// Fenced: a verified physical fence attestation covering the domain.
	Fenced
)

func (m Method) String() string {
	return map[Method]string{Cooperative: "COOPERATIVE", Fenced: "FENCED"}[m]
}

// Answer is a participant's answer to a close request (P6).
type Answer uint8

const (
	// AnswerClosed is CLOSED(P): P is synced for every volume of the
	// predecessor and the domain is quiesced.
	AnswerClosed Answer = iota + 1
	// AnswerSuperseded is SUPERSEDED(Ef, Tf): the floor is above P.
	AnswerSuperseded
	// AnswerConflict: a different promise at the same counters.
	AnswerConflict
	// AnswerUnknownPredecessor: the predecessor authority is not retained.
	AnswerUnknownPredecessor
	// AnswerRefused: the domain cannot close cooperatively (a mounted cache
	// domain before G-08).
	AnswerRefused
	// AnswerLowRevision is REFUSED(registry-revision): the floor (Ef, Tf) is not
	// above P, but the node keeps a promise of a higher registry revision and
	// never takes P. The attempt must rediscover. It is not AnswerRefused: the
	// domain can close cooperatively, and its launch needs no fence for this.
	AnswerLowRevision
)

// Reply is one participant answer. Promise is the canonical promise body
// (CLOSED and CONFLICT); Epoch and Term are the refusing floor (SUPERSEDED and
// REFUSED(registry-revision)).
// Frontier is the domain's issued frontier for CLOSED.
// For a launch that is over, a later one of the same node gives it (Cooperative).
type Reply struct {
	Domain      Key
	Answer      Answer
	Promise     []byte
	Epoch, Term uint64
	Frontier    uint64
}

// Completion is the controller's FENCE_COMPLETED record for one domain.
type Completion struct {
	Domain   Key
	Promise  []byte
	Method   Method
	Ref      record.Hash // attestation (Fenced); zero for Cooperative
	Frontier uint64      // Cooperative only; an attestation supplies none
	Ordinal  uint64
}

// CompletionLog is the controller's durable record. AppendCompletion returns
// only after the record is durable.
type CompletionLog interface {
	AppendCompletion(context.Context, Completion) error
}

// CloserConfig is one attempt's inventory: one promise per predecessor
// authority (P1b), all of one transition, and every domain of every
// predecessor.
type CloserConfig struct {
	Promises  []record.TransitionPromise
	Inventory []Domain
	Log       CompletionLog
	Verifier  Verifier
}

type entry struct {
	d      Domain
	state  State
	reason string
}

// Closer is the controller side of the per-domain close for one attempt.
// It is safe for concurrent use. Once a participant answered that the attempt
// must rediscover or is in conflict, the attempt is over: the Closer then takes
// no answer, no exclusion and no request any more, and is never complete.
type Closer struct {
	mu         sync.Mutex
	transition record.UUID
	promises   map[record.Hash][]byte
	order      []Key
	domains    map[Key]*entry
	log        CompletionLog
	verifier   Verifier
	records    []Completion
	failed     error
	ended      error // ErrRediscover or ErrQuarantine
}

// NewCloser validates the inventory: promises share Transition, Epoch, Term
// and RegistryRevision, each predecessor has exactly one promise and at
// least one domain, and every domain has its predecessor's promise.
func NewCloser(cfg CloserConfig) (*Closer, error) {
	if len(cfg.Promises) == 0 || len(cfg.Inventory) == 0 || cfg.Log == nil || cfg.Verifier == nil {
		return nil, fmt.Errorf("%w: closer configuration", ErrInvalid)
	}
	c := &Closer{transition: cfg.Promises[0].Transition, promises: map[record.Hash][]byte{}, domains: map[Key]*entry{}, log: cfg.Log, verifier: cfg.Verifier}
	first := cfg.Promises[0]
	for _, p := range cfg.Promises {
		if p.Transition != first.Transition || p.Epoch != first.Epoch || p.Term != first.Term || p.RegistryRevision != first.RegistryRevision {
			return nil, fmt.Errorf("%w: promises of one attempt must share transition and counters", ErrInvalid)
		}
		b, err := record.EncodeTransitionPromise(p)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
		}
		if _, dup := c.promises[p.PredecessorAuthority]; dup {
			return nil, fmt.Errorf("%w: two promises for one predecessor", ErrInvalid)
		}
		c.promises[p.PredecessorAuthority] = b
	}
	used := map[record.Hash]bool{}
	for _, d := range cfg.Inventory {
		if !d.valid() || c.promises[d.Predecessor] == nil || c.domains[d.Key] != nil {
			return nil, fmt.Errorf("%w: inventory domain %s", ErrInvalid, d.Key)
		}
		used[d.Predecessor] = true
		c.domains[d.Key] = &entry{d: d, state: Open}
		c.order = append(c.order, d.Key)
	}
	if len(used) != len(c.promises) {
		return nil, fmt.Errorf("%w: a predecessor has no inventory domain", ErrInvalid)
	}
	return c, nil
}

// Request marks a close request as sent: OPEN or UNKNOWN become CLOSING.
func (c *Closer) Request(k Key) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.overLocked(); err != nil {
		return err
	}
	e, err := c.entryLocked(k)
	if err != nil {
		return err
	}
	if e.state != Closed {
		e.state = Closing
	}
	return nil
}

// Unknown records that a domain did not answer (timeout, silence, dead
// socket, TTL expiry, unknown stop result). A closed domain stays closed.
func (c *Closer) Unknown(k Key, reason string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, err := c.entryLocked(k)
	if err != nil {
		return err
	}
	if e.state != Closed {
		e.state, e.reason = Unknown, reason
	}
	return nil
}

// Reply applies one participant answer. Only CLOSED(P_k) from the domain's
// exact launch, with P_k's exact bytes, closes it, and only after the
// FENCE_COMPLETED record is durable.
func (c *Closer) Reply(ctx context.Context, r Reply) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.overLocked(); err != nil {
		return err
	}
	e, ok := c.domains[r.Domain]
	if !ok {
		return fmt.Errorf("%w: no inventory domain %s", ErrNotPositive, r.Domain)
	}
	switch r.Answer {
	case AnswerClosed:
	case AnswerSuperseded:
		c.ended = fmt.Errorf("%w: %s floor (%d,%d)", ErrRediscover, r.Domain, r.Epoch, r.Term)
		return c.ended
	case AnswerLowRevision:
		c.ended = fmt.Errorf("%w: %s refused the registry revision for good, floor (%d,%d)", ErrRediscover, r.Domain, r.Epoch, r.Term)
		return c.ended
	case AnswerConflict:
		c.ended = fmt.Errorf("%w: %s", ErrQuarantine, r.Domain)
		return c.ended
	case AnswerRefused:
		return fmt.Errorf("%w: %s refused", ErrG08, r.Domain)
	default:
		return fmt.Errorf("%w: %s answered %d", ErrNotPositive, r.Domain, r.Answer)
	}
	if !bytes.Equal(r.Promise, c.promises[r.Domain.Predecessor]) {
		return fmt.Errorf("%w: %s closed with another promise", ErrNotPositive, r.Domain)
	}
	if e.d.Kind == View && e.d.Mounted {
		return fmt.Errorf("%w: cooperative close of mounted %s", ErrG08, r.Domain)
	}
	if e.state == Closed {
		return nil // idempotent retry
	}
	return c.completeLocked(ctx, e, Completion{Method: Cooperative, Frontier: r.Frontier})
}

// Fence applies a verified attestation: every covered, unclosed domain is
// closed by exclusion. It returns the keys it closed. An unverified
// attestation closes nothing.
func (c *Closer) Fence(ctx context.Context, a Attestation) ([]Key, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.overLocked(); err != nil {
		return nil, err
	}
	if err := c.verifier.Verify(a); err != nil {
		return nil, fmt.Errorf("%w: attestation: %v", ErrNotPositive, err)
	}
	var closed []Key
	for _, k := range c.order {
		e := c.domains[k]
		if e.state == Closed || !a.Covers(k) {
			continue
		}
		if err := c.completeLocked(ctx, e, Completion{Method: Fenced, Ref: a.Ref}); err != nil {
			return closed, err
		}
		closed = append(closed, k)
	}
	return closed, nil
}

func (c *Closer) completeLocked(ctx context.Context, e *entry, r Completion) error {
	r.Domain, r.Promise, r.Ordinal = e.d.Key, slices.Clone(c.promises[e.d.Predecessor]), uint64(len(c.records)+1)
	if err := c.log.AppendCompletion(ctx, r); err != nil {
		c.failed = fmt.Errorf("%w: %v", ErrFailed, err)
		return c.failed
	}
	c.records = append(c.records, r)
	e.state, e.reason = Closed, ""
	return nil
}

// overLocked is why nothing is closed any more, nil while the attempt goes on.
func (c *Closer) overLocked() error {
	if c.failed != nil {
		return c.failed
	}
	return c.ended
}

func (c *Closer) entryLocked(k Key) (*entry, error) {
	e, ok := c.domains[k]
	if !ok {
		return nil, fmt.Errorf("%w: no inventory domain %s", ErrInvalid, k)
	}
	return e, nil
}

// State returns a domain's state (zero for a key outside the inventory).
func (c *Closer) State(k Key) State {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.domains[k]; ok {
		return e.state
	}
	return 0
}

// Status is the gate-relevant summary of an attempt's close set.
type Status struct {
	Transition record.UUID
	Complete   bool
	Waiting    []Key  // unclosed domains, inventory order
	Reason     string // WAITING(exclusion) while incomplete, SUPERSEDED or QUARANTINED once the attempt is over
}

// Status reports whether every domain of every predecessor has a close
// record. A failed closer, or one whose attempt is over, is never complete.
func (c *Closer) Status() Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := Status{Transition: c.transition}
	for _, k := range c.order {
		if c.domains[k].state != Closed {
			st.Waiting = append(st.Waiting, k)
		}
	}
	st.Complete = len(st.Waiting) == 0 && c.overLocked() == nil
	switch {
	case errors.Is(c.ended, ErrQuarantine):
		st.Reason = "QUARANTINED"
	case c.ended != nil:
		st.Reason = "SUPERSEDED"
	case !st.Complete:
		st.Reason = "WAITING(exclusion)"
	}
	return st
}

// Completions returns a copy of the FENCE_COMPLETED records in order.
func (c *Closer) Completions() []Completion {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.records)
}
