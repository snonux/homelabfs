package fence

import (
	"context"
	"fmt"
	"slices"
	"sync"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// RecordKind is one of the node-local P7 records.
type RecordKind uint8

const (
	// Detected is AUTHORITY_UNCERTAIN_DETECTED.
	Detected RecordKind = iota + 1
	// FenceRequested is FENCE_REQUESTED (a request intent, not a fence).
	FenceRequested
	// Withdrawn is FENCE_REQUEST_WITHDRAWN.
	Withdrawn
)

func (k RecordKind) String() string {
	return map[RecordKind]string{Detected: "AUTHORITY_UNCERTAIN_DETECTED", FenceRequested: "FENCE_REQUESTED", Withdrawn: "FENCE_REQUEST_WITHDRAWN"}[k]
}

// Record is one node-local P7 record. Ref is the detection ordinal of a
// request and the request ordinal of a withdrawal. Time is diagnostic only.
type Record struct {
	Kind      RecordKind
	Ordinal   uint64
	Closure   record.UUID
	Authority record.Hash
	Launch    record.Launch
	Cause     string
	Ref       uint64
	Time      int64
}

// RecordLog is the node's control-root record log. Append returns only
// after the record is durable; Records returns every durable record.
type RecordLog interface {
	Append(context.Context, Record) error
	Records() []Record
}

// MemLog is an in-memory RecordLog for tests and the simulator. Fail, when
// set, makes every Append fail.
type MemLog struct {
	mu      sync.Mutex
	Fail    error
	records []Record
}

// Append implements RecordLog.
func (l *MemLog) Append(_ context.Context, r Record) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.Fail != nil {
		return l.Fail
	}
	l.records = append(l.records, r)
	return nil
}

// Records implements RecordLog.
func (l *MemLog) Records() []Record {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.records)
}

// GateState is the serving gate's state.
type GateState uint8

const (
	// Serving admits and completes under the installed authority.
	Serving GateState = iota + 1
	// Gated: uncertainty detected; a fence request is outstanding.
	Gated
	// Withdrawing: revalidated and withdrawal written; waiting for the
	// controller to record it.
	Withdrawing
	// Superseded: an attempt was allocated meanwhile; the closure never
	// reopens under this authority.
	Superseded
	// Awaiting: a successor gate before activation.
	Awaiting
	// Failed: a record could not be written; refuses everything.
	Failed
)

func (s GateState) String() string {
	return map[GateState]string{Serving: "SERVING", Gated: "GATED", Withdrawing: "WITHDRAWING", Superseded: "SUPERSEDED", Awaiting: "AWAITING", Failed: "FAILED"}[s]
}

// Op is the class of a client call. Reads are gated like mutations.
type Op uint8

const (
	// Read is any read, including cached reads served by this node.
	Read Op = iota + 1
	// Mutation is any write-class call.
	Mutation
)

// GateConfig names the node's closure, installed authority and launch.
type GateConfig struct {
	Closure   record.UUID
	Authority record.Hash
	Launch    record.Launch
	Log       RecordLog
	Clock     func() int64 // diagnostic time; optional
}

// ServingGate is one node's admission and completion gate for one closure.
// It is safe for concurrent use.
type ServingGate struct {
	mu         sync.Mutex
	cfg        GateConfig
	state      GateState
	ordinal    uint64
	request    uint64 // ordinal of the outstanding FENCE_REQUESTED
	withdrawal uint64 // ordinal of the written FENCE_REQUEST_WITHDRAWN
	transition record.UUID
	manifest   record.Hash
	resume     GateState // state a successor takes on Activate (from its log)
}

// openGate builds a gate and derives its start state from the durable log:
// a gate is never rebuilt open over an unresolved fence request (P7).
func openGate(ctx context.Context, cfg GateConfig, state GateState) (*ServingGate, error) {
	if !cfg.Closure.Valid() || cfg.Authority == (record.Hash{}) || !cfg.Launch.Node.Valid() || cfg.Log == nil {
		return nil, fmt.Errorf("%w: gate configuration", ErrInvalid)
	}
	g := &ServingGate{cfg: cfg, state: state, resume: Serving}
	for _, r := range cfg.Log.Records() {
		g.ordinal = max(g.ordinal, r.Ordinal)
	}
	derived, err := g.recover(ctx)
	if err != nil {
		return nil, err
	}
	if state == Awaiting {
		g.resume = derived
	} else {
		g.state = derived
	}
	return g, nil
}

// recover replays this gate's own records (same closure, authority and
// launch). An unwithdrawn request is GATED; a detection whose request was
// never written is GATED and the request is written now; a written
// withdrawal waits for the controller's acknowledgement (WITHDRAWING), which
// is not in the node log and is therefore retried by the controller.
func (g *ServingGate) recover(ctx context.Context) (GateState, error) {
	var detected, request, withdrawal uint64
	for _, r := range g.cfg.Log.Records() {
		if r.Closure != g.cfg.Closure || r.Authority != g.cfg.Authority || r.Launch != g.cfg.Launch {
			continue
		}
		switch {
		case r.Kind == Detected:
			detected, request, withdrawal = r.Ordinal, 0, 0
		case r.Kind == FenceRequested && r.Ref == detected:
			detected, request = 0, r.Ordinal
		case r.Kind == Withdrawn && request != 0 && r.Ref == request:
			withdrawal = r.Ordinal
		}
	}
	switch {
	case detected != 0:
		req, err := g.appendLocked(ctx, Record{Kind: FenceRequested, Ref: detected})
		if err != nil {
			return Failed, err
		}
		g.request = req
		return Gated, nil
	case withdrawal != 0:
		g.request, g.withdrawal = request, withdrawal
		return Withdrawing, nil
	case request != 0:
		g.request = request
		return Gated, nil
	}
	return Serving, nil
}

// NewServingGate opens a gate for the installed authority. It serves unless
// its log holds an unresolved fence request for the same closure, authority
// and launch.
func NewServingGate(ctx context.Context, cfg GateConfig) (*ServingGate, error) {
	return openGate(ctx, cfg, Serving)
}

// NewSuccessorGate opens a successor gate for one transition and manifest;
// it serves only after Activate.
func NewSuccessorGate(ctx context.Context, cfg GateConfig, transition record.UUID, manifest record.Hash) (*ServingGate, error) {
	if !transition.Valid() || manifest == (record.Hash{}) {
		return nil, fmt.Errorf("%w: successor transition", ErrInvalid)
	}
	g, err := openGate(ctx, cfg, Awaiting)
	if err != nil {
		return nil, err
	}
	g.transition, g.manifest = transition, manifest
	return g, nil
}

// Admit refuses every new call, reads included, unless the gate serves.
func (g *ServingGate) Admit(op Op) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.state != Serving {
		return fmt.Errorf("%w: %v while %v", ErrGated, op, g.state)
	}
	return nil
}

// Complete refuses to complete (reply success for) already admitted work
// unless the gate serves; the work stays pending.
func (g *ServingGate) Complete() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.state != Serving {
		return fmt.Errorf("%w: completion while %v", ErrGated, g.state)
	}
	return nil
}

// Detect gates at once, then writes AUTHORITY_UNCERTAIN_DETECTED and
// FENCE_REQUESTED. A gate already gated or closed records nothing new.
func (g *ServingGate) Detect(ctx context.Context, cause string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.state != Serving && g.state != Withdrawing {
		return nil
	}
	g.state = Gated
	d, err := g.appendLocked(ctx, Record{Kind: Detected, Cause: cause})
	if err != nil {
		return err
	}
	if g.request, err = g.appendLocked(ctx, Record{Kind: FenceRequested, Ref: d}); err != nil {
		return err
	}
	return nil
}

// QuorumRestored is the coordination store becoming reachable again. It
// changes nothing: quorum returning never reopens the gate.
func (g *ServingGate) QuorumRestored() {}

// VolumeCounters is one member volume's evidence for reopening: the
// installed authority's epoch, the node's floor and a fresh GetGrant
// (Granted false when no allocation was ever recorded).
type VolumeCounters struct {
	Volume                record.UUID
	InstalledEpoch        uint64
	FloorEpoch, FloorTerm uint64
	Granted               bool
	GrantEpoch, GrantTerm uint64
}

// Revalidation is the evidence of P7 conditions 1 and 2.
type Revalidation struct {
	G06     bool // three-part check passed: same authority, continuous A
	Volumes []VolumeCounters
}

// Revalidate checks P7 conditions 1 and 2 on a gated closure and writes
// FENCE_REQUEST_WITHDRAWN. The gate stays closed until Acknowledged. A grant
// above the floor supersedes the closure for good (ErrRediscover).
func (g *ServingGate) Revalidate(ctx context.Context, r Revalidation) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	switch g.state {
	case Withdrawing:
		return nil // the withdrawal is written; waiting for the acknowledgement
	case Gated:
	default:
		return fmt.Errorf("%w: revalidation while %v", ErrInvalid, g.state)
	}
	// A higher grant closes the authority whatever the G-06 outcome.
	for _, v := range r.Volumes {
		if v.Granted && (v.GrantEpoch > v.FloorEpoch || v.GrantTerm > v.FloorTerm) {
			g.state = Superseded
			return fmt.Errorf("%w: volume %v grant (%d,%d) above floor (%d,%d)", ErrRediscover, v.Volume, v.GrantEpoch, v.GrantTerm, v.FloorEpoch, v.FloorTerm)
		}
	}
	if !r.G06 || len(r.Volumes) == 0 {
		return fmt.Errorf("%w: G-06 check has not passed", ErrGated)
	}
	for _, v := range r.Volumes {
		if !countersEqual(v) {
			return fmt.Errorf("%w: volume %v counters not equal to the floor", ErrGated, v.Volume)
		}
	}
	w, err := g.appendLocked(ctx, Record{Kind: Withdrawn, Ref: g.request})
	if err != nil {
		return err
	}
	g.state, g.withdrawal = Withdrawing, w
	return nil
}

// countersEqual is P7 condition 2 for one volume. With no allocation ever
// recorded, the floor must be empty (the genesis case).
func countersEqual(v VolumeCounters) bool {
	if !v.Granted {
		return v.FloorEpoch == 0 && v.FloorTerm == 0
	}
	return v.GrantEpoch == v.FloorEpoch && v.GrantTerm == v.FloorTerm && v.FloorEpoch == v.InstalledEpoch
}

// Acknowledged is the controller's recorded withdrawal: only the ordinal of
// the written withdrawal reopens the gate.
func (g *ServingGate) Acknowledged(withdrawal uint64) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.state != Withdrawing || withdrawal != g.withdrawal {
		return fmt.Errorf("%w: acknowledgement %d while %v (withdrawal %d)", ErrGated, withdrawal, g.state, g.withdrawal)
	}
	g.state, g.request, g.withdrawal = Serving, 0, 0
	return nil
}

// Installed is a completed INSTALLING step.
type Installed struct {
	Transition record.UUID
	Manifest   record.Hash
}

// Activate opens a successor gate: every inventory domain of every
// predecessor has a close record of this transition, and INSTALLING
// completed for this gate's manifest.
func (g *ServingGate) Activate(st Status, inst Installed) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	switch {
	case g.state != Awaiting:
		return fmt.Errorf("%w: activation while %v", ErrGated, g.state)
	case !st.Complete || st.Transition != g.transition:
		return fmt.Errorf("%w: close set incomplete (%d domains waiting)", ErrGated, len(st.Waiting))
	case inst.Transition != g.transition || inst.Manifest != g.manifest:
		return fmt.Errorf("%w: install of another transition or manifest", ErrGated)
	}
	g.state = g.resume
	return nil
}

// State returns the gate state.
func (g *ServingGate) State() GateState {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.state
}

// Withdrawal returns the ordinal of the written, unacknowledged withdrawal.
func (g *ServingGate) Withdrawal() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.withdrawal
}

func (g *ServingGate) appendLocked(ctx context.Context, r Record) (uint64, error) {
	g.ordinal++
	r.Ordinal, r.Closure, r.Authority, r.Launch = g.ordinal, g.cfg.Closure, g.cfg.Authority, g.cfg.Launch
	if g.cfg.Clock != nil {
		r.Time = g.cfg.Clock()
	}
	if err := g.cfg.Log.Append(ctx, r); err != nil {
		g.state = Failed
		return 0, fmt.Errorf("%w: %v: %v", ErrFailed, r.Kind, err)
	}
	return r.Ordinal, nil
}
