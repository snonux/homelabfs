// Package memory implements the memory recipient M of the all-origin commit
// handshake (Replication-protocol.md "Commit and publication handshake"): A
// for a remote origin, B for an owner-origin write. M verifies each phase,
// reserves Memory-pool credits, copies and owns the bytes, and only then emits
// its PREPARED, CHOICE or RESULT MemoryAcceptance frame.
//
// The acceptance ledger is RAM. Its asynchronous persistence format is not
// specified yet (gap G-10), so nothing here writes a durable source. Retained
// bytes are released only by verified durable coverage or a protected
// transfer (or a receipt never emitted, which leaves no obligation); reply,
// disconnect, timeout and buffer reuse cannot release them.
//
// M also retains O's synced BARRIER frames (barrier.go) under the same
// release rule; a barrier receipt is a session fact, not a frame.
// No transport, session or serving path is wired to this package.
package memory

import (
	"errors"
	"sync"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/journal/record"
)

var (
	ErrAuthority   = errors.New("memory: grant authority is not the installed authority")
	ErrRole        = errors.New("memory: this launch is not the grant's memory recipient")
	ErrOrder       = errors.New("memory: grant is not the next reservation after the known predecessor")
	ErrConflict    = errors.New("memory: conflicting frame for an already accepted slot or phase")
	ErrDependency  = errors.New("memory: dependency bytes incomplete or not referenced")
	ErrInvalid     = errors.New("memory: frame fails its phase binding")
	ErrState       = errors.New("memory: phase not allowed in the current holding state")
	ErrCapacity    = errors.New("memory: Memory-pool credits exhausted")
	ErrCoverage    = errors.New("memory: durable coverage not verified")
	ErrTransfer    = errors.New("memory: transfer not protected")
	ErrLost        = errors.New("memory: this launch lost what it retained under the authority")
	ErrTransferred = errors.New("memory: obligation was transferred to another holder")
)

// Phase is the last acceptance M emitted for one grant.
type Phase uint8

const (
	PreparedAccepted Phase = iota + 1 // PREPARED_ACCEPT emitted.
	ChoiceAccepted                    // COMMIT_ACCEPT (or DECLINE retention) emitted.
	ResultAccepted                    // RESULT_ACCEPT emitted.
)

// Stream allocates M's own creator positions. history names the grant's
// volume history; the returned stream must be M's stream for that history
// (Origin equal to creator.Node). M's acceptances share that sequence space
// with every other frame M creates, so the allocator is the node's, not ours.
type Stream interface {
	Next(history record.OriginStream, creator record.Launch) (record.OriginStream, uint64, error)
}

// Coverage asks whether a durable source equivalent to M's retained copy
// exists. The structural checks are done; the verifier authenticates the
// assertion (it must not accept a reply, ACK or socket send as coverage). Frames
// are the creators' frames that M holds for the grant and will forget: O's fragment,
// choice and result and the grant's dependencies. A barrier has none.
type Coverage struct {
	Grant  record.NormalRef
	Slot   record.OrderedSlot
	Source record.SourceCoverage
	Frames []record.NormalRef
}

// CoverageVerifier authenticates a SourceCoverage assertion. Release calls it from
// any goroutine and without M's lock.
type CoverageVerifier interface {
	VerifyCoverage(Coverage) error
}

// Transfer asks whether To has taken protected ownership of the obligation.
// Acceptances are the MemoryAcceptance refs M emitted for the grant, in
// phase order: the kind-5 obligations a placement manifest moves.
type Transfer struct {
	Grant       record.NormalRef
	Slot        record.OrderedSlot
	Phase       Phase
	From, To    record.Launch
	Acceptances []record.NormalRef
	Evidence    []byte
}

// TransferVerifier authenticates a protected handoff.
type TransferVerifier interface {
	VerifyTransfer(Transfer) error
}

// Config is immutable after New. Authority is the installed NormalAuthority;
// Self must be its Sequencer (A) or OwnerPartner (B). Baseline is the explicit
// baseline hash serial 1 must name. Limits bound the Memory class only.
// Coverage and Transfer may be nil, which leaves every obligation retained.
type Config struct {
	Self      record.Launch
	Authority record.NormalAuthority
	Baseline  record.Hash
	Limits    admission.Limits
	Stream    Stream
	Coverage  CoverageVerifier
	Transfer  TransferVerifier
	Now       func() record.Time
	OneOrder  *OneOrder // shared with the phase role; nil, the default: runs are disabled
}

// Acceptance is one emitted MemoryAcceptance frame and its exact identity.
type Acceptance struct {
	Ref   record.NormalRef
	Frame []byte
}

// Holding is a snapshot of one retained grant obligation.
type Holding struct {
	Grant    record.NormalRef
	Slot     record.OrderedSlot
	Origin   record.Launch
	Phase    Phase
	Outcome  uint8 // 0 before CHOICE, then COMMIT=1 or DECLINE=2.
	Selected record.SelectedRef
	Bytes    uint64 // owned frame bytes across all phases
	Accepted []Acceptance
}

// Recipient is M's state machine for one installed closure authority. All
// methods are safe for concurrent use.
type Recipient struct {
	cfg       Config
	authority record.Hash
	budget    *admission.Budget
	gate      *gate

	mu          sync.Mutex
	held        map[record.NormalRef]*holding
	pending     *holding            // the one reserved, not yet resolved slot
	last        *record.SelectedRef // last selected slot this M retained
	transferred map[record.NormalRef]record.Launch
	handedOff   *record.OrderedSlot // unresolved slot transferred away; stays reserved
	barriers    map[record.NormalRef]*barrierHolding
	adopted     *record.Adoption // the slot that a restarted origin's next launch ends, or nil
}

// Adopt lets the successor of a restarted origin end the slot that a names. The caller
// has A's seal for it on disk.
func (r *Recipient) Adopt(a *record.Adoption) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.adopted = a
}

// New validates the installed authority and M's role in it.
func New(cfg Config) (*Recipient, error) {
	h, err := record.NormalAuthorityHash(cfg.Authority)
	if err != nil {
		return nil, err
	}
	if cfg.Self != cfg.Authority.Sequencer && cfg.Self != cfg.Authority.OwnerPartner {
		return nil, ErrRole
	}
	if cfg.Stream == nil {
		return nil, errors.New("memory: stream allocator is required")
	}
	if cfg.OneOrder != nil && !cfg.OneOrder.Binds(cfg.Self, h, cfg.Baseline) {
		return nil, errors.New("memory: the one order is another launch's, authority's or baseline's")
	}
	g := &gate{permits: map[string]string{}}
	var pools [admission.ClassCount]admission.Limits
	pools[admission.Memory] = cfg.Limits
	budget, err := admission.New(admission.Config{Pools: pools, Policy: g})
	if err != nil {
		return nil, err
	}
	return &Recipient{cfg: cfg, authority: h, budget: budget, gate: g, held: map[record.NormalRef]*holding{}, transferred: map[record.NormalRef]record.Launch{}}, nil
}

// Holding returns a snapshot of the retained obligation for grant.
func (r *Recipient) Holding(grant record.NormalRef) (Holding, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	h, ok := r.held[grant]
	if !ok {
		return Holding{}, false
	}
	return h.snapshot(), true
}

// Usage reports Memory-pool accounting for retained obligations.
func (r *Recipient) Usage() admission.Usage { return r.budget.Usage() }

// Disconnect records that a session to peer ended. It never releases or
// shortens retention: it returns how many obligations of peer remain held.
func (r *Recipient) Disconnect(peer record.Launch) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, h := range r.held {
		if h.grant.OriginLaunch == peer || h.grant.Authority.Sequencer == peer {
			n++
		}
	}
	return n
}

func (r *Recipient) now() record.Time {
	if r.cfg.Now == nil {
		return record.Time{}
	}
	return r.cfg.Now()
}
