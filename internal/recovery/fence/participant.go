package fence

import (
	"context"
	"fmt"
	"sync"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/promise"
)

// PromiseStore is the RC07 store (promise.Store satisfies it). Promise
// returns Accepted or Duplicate only after the promise is synced for every
// volume of the predecessor.
type PromiseStore interface {
	Promise(ctx context.Context, pred record.NormalAuthority, p record.TransitionPromise, grants promise.GrantReader) (promise.Result, error)
	// Closed is nil only while the floor lets the authority act. It never waits.
	Closed(record.NormalAuthority) error
}

// Flusher serializes after work already handed to an asynchronous append
// (the sequencer's grants) and flushes it, returning the issued frontier.
type Flusher interface {
	Flush(context.Context) (uint64, error)
}

// ParticipantConfig is one domain's side of the close. Predecessor is the
// resolved predecessor authority (the caller resolves retained HFSNOBJ
// bytes); its hash must be the domain's predecessor.
type ParticipantConfig struct {
	Domain      Domain
	Predecessor record.NormalAuthority
	Store       PromiseStore
	Grants      promise.GrantReader // for the counter-floor row; may be nil
	Flush       Flusher             // a SequencerGate without one cannot be closed; else optional
}

// Participant serializes a domain's close with its pending appends, syncs
// and receipts: each of those runs between Admit and its done call, and
// Close admits nothing new, persists the promise, then waits for every
// admitted operation before it answers.
type Participant struct {
	cfg      ParticipantConfig
	mu       sync.Mutex
	inflight int
	idle     chan struct{} // closed when inflight drops to zero; nil if idle
	halt     chan struct{} // closed by Stop
	stopped  bool
}

// NewParticipant validates the configuration.
func NewParticipant(cfg ParticipantConfig) (*Participant, error) {
	if !cfg.Domain.valid() || cfg.Store == nil {
		return nil, fmt.Errorf("%w: participant configuration", ErrInvalid)
	}
	h, err := record.NormalAuthorityHash(cfg.Predecessor)
	if err != nil || h != cfg.Domain.Predecessor {
		return nil, fmt.Errorf("%w: predecessor authority does not match the domain", ErrInvalid)
	}
	return &Participant{cfg: cfg, halt: make(chan struct{})}, nil
}

// Admit starts one append, sync or receipt under the predecessor. It is
// refused once a close began, and while the promise floor closes the
// predecessor or cannot judge it: the promise may have come before a restart,
// or for another authority over the same volume. done must be called exactly once.
func (p *Participant) Admit() (done func(), err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopped {
		return nil, fmt.Errorf("%w: %s is closing", ErrGated, p.cfg.Domain.Key)
	}
	if err := p.cfg.Store.Closed(p.cfg.Predecessor); err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrGated, p.cfg.Domain.Key, err)
	}
	p.inflight++
	var once sync.Once
	return func() { once.Do(p.release) }, nil
}

// Domain returns the domain this participant closes.
func (p *Participant) Domain() Domain { return p.cfg.Domain }

// Flusher returns what its close asks for the issued frontier, or nil.
func (p *Participant) Flusher() Flusher { return p.cfg.Flush }

// Stop admits nothing more under the predecessor, for good. It waits for
// nothing and writes nothing.
func (p *Participant) Stop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.stopped {
		p.stopped = true
		close(p.halt)
	}
}

// Stopped is closed once Stop was called. A floor that closes the predecessor does not
// close it; Admit tells that.
func (p *Participant) Stopped() <-chan struct{} { return p.halt }

// Promise is the first half of Close: it stops admissions and hands pr to the
// promise store. It closes nothing; its result is no CLOSED(P).
func (p *Participant) Promise(ctx context.Context, pr record.TransitionPromise) (promise.Result, error) {
	p.Stop()
	res, err := p.cfg.Store.Promise(ctx, p.cfg.Predecessor, pr, p.cfg.Grants)
	if err != nil {
		return promise.Result{}, fmt.Errorf("persist promise: %w", err)
	}
	return res, nil
}

func (p *Participant) release() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.inflight--
	if p.inflight == 0 && p.idle != nil {
		close(p.idle)
		p.idle = nil
	}
}

// Close runs the close handshake for promise pr. A nil error comes with a
// Reply to send; an error means no reply (the controller sees silence).
func (p *Participant) Close(ctx context.Context, pr record.TransitionPromise) (Reply, error) {
	r := Reply{Domain: p.cfg.Domain.Key}
	if pr.PredecessorAuthority != p.cfg.Domain.Predecessor {
		r.Answer = AnswerUnknownPredecessor
		return r, nil
	}
	res, err := p.Promise(ctx, pr) // no new admission under the predecessor from here on
	if err != nil {
		return Reply{}, err
	}
	switch res.Outcome {
	case promise.Accepted, promise.Duplicate:
	case promise.Superseded:
		r.Answer, r.Epoch, r.Term = AnswerSuperseded, res.Epoch, res.Term
		return r, nil
	case promise.LowRevision:
		r.Answer, r.Epoch, r.Term = AnswerLowRevision, res.Epoch, res.Term
		return r, nil
	case promise.Conflict:
		r.Answer, r.Promise = AnswerConflict, res.Existing
		return r, nil
	default:
		return Reply{}, fmt.Errorf("persist promise: %v", res.Outcome)
	}
	if err := p.Drain(ctx); err != nil {
		return Reply{}, err
	}
	if p.cfg.Domain.Kind == View && p.cfg.Domain.Mounted {
		r.Answer = AnswerRefused
		return r, nil
	}
	if p.cfg.Domain.Kind == SequencerGate && p.cfg.Flush == nil {
		return Reply{}, fmt.Errorf("%w: %s has no source of its issued frontier", ErrInvalid, p.cfg.Domain.Key)
	}
	if p.cfg.Flush != nil {
		if r.Frontier, err = p.cfg.Flush.Flush(ctx); err != nil {
			return Reply{}, fmt.Errorf("flush: %w", err)
		}
	}
	if r.Promise, err = record.EncodeTransitionPromise(pr); err != nil {
		return Reply{}, err
	}
	r.Answer = AnswerClosed
	return r, nil
}

// Drain waits until every operation admitted before Stop finished.
func (p *Participant) Drain(ctx context.Context) error {
	p.mu.Lock()
	if p.inflight == 0 {
		p.mu.Unlock()
		return nil
	}
	if p.idle == nil {
		p.idle = make(chan struct{})
	}
	idle := p.idle
	p.mu.Unlock()
	select {
	case <-idle:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
