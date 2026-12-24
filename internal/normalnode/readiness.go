package normalnode

// Readiness gating (R22; Replication-protocol.md, "Readiness gating (R22)").
// With ReplicationConfig.Readiness set, the node keeps one recovery.Status
// per closure (Takeover.md, R17 addendum, "Restart phases and readiness
// mapping") and serves a closure only while that status is ServingReady:
// Replication.Ready, and so every inbound admission, A's gated reads, the
// local origin and the local read path, refuse anything else. A closure with
// no reported status, or an invalid one, is not ServingReady (fail closed).
// Nil, the default, builds none of it and the R11 gate is unchanged.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/replication/origin"
)

// ReadinessOptions turns on readiness gating (R22). It has no fields yet.
// A restart driver reports statuses through Replication.ReportReadiness,
// which refuses a status for any authority but the installed one (W1); the
// gate's own exported Report does not check that and is for tests only (W1
// "Not done": narrow it). No daemon path reports a status yet.
type ReadinessOptions struct{}

// ErrNotServingReady reports that the installed closure is not ServingReady.
// It wraps ErrNotReady, so every existing ErrNotReady check still holds.
var ErrNotServingReady = fmt.Errorf("%w: closure not ServingReady", ErrNotReady)

// ReadinessGate holds the latest restart or transition status of each
// closure, keyed to the authority hash it was reported under (W1, closing
// R22's stale-status window). It never calls Replication, so Replication may
// consult it under its own lock.
type ReadinessGate struct {
	mu       sync.Mutex
	statuses map[record.UUID]gateEntry
}

// gateEntry is one closure's status and the authority it describes.
type gateEntry struct {
	hash   record.Hash
	status recovery.Status
}

// NewReadinessGate returns a gate with no closure known: nothing is ready.
func NewReadinessGate() *ReadinessGate {
	return &ReadinessGate{statuses: map[record.UUID]gateEntry{}}
}

// Report records s as its closure's current status under authority hash.
// A status outside the defined phases and holds is refused and forgets the
// closure's earlier status, so it reads unknown (never ServingReady) rather
// than stale. The gate admits only under the hash it was reported with, so a
// report naming another authority never serves the installed one; drivers
// report through Replication.ReportReadiness, which also refuses it.
func (g *ReadinessGate) Report(hash record.Hash, s recovery.Status) error {
	if !s.Closure.Valid() {
		return fmt.Errorf("normalnode: readiness for no closure")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if !s.Valid() {
		delete(g.statuses, s.Closure)
		return fmt.Errorf("normalnode: closure %v: undefined phase %d or hold %d", s.Closure, s.Phase, s.Hold)
	}
	g.statuses[s.Closure] = gateEntry{hash: hash, status: s}
	return nil
}

// Forget drops a closure's status; it then reads unknown.
func (g *ReadinessGate) Forget(closure record.UUID) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.statuses, closure)
}

// Status returns the closure's status. An unknown closure returns
// Status{Closure: closure}, whose readiness is the unknown-status row.
func (g *ReadinessGate) Status(closure record.UUID) (recovery.Status, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	e, ok := g.statuses[closure]
	if !ok {
		return recovery.Status{Closure: closure}, false
	}
	return e.status, true
}

// Statuses returns every known closure's status in closure UUID order.
func (g *ReadinessGate) Statuses() []recovery.Status {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]recovery.Status, 0, len(g.statuses))
	for _, e := range g.statuses {
		out = append(out, e.status)
	}
	slices.SortFunc(out, func(a, b recovery.Status) int { return bytes.Compare(a.Closure[:], b.Closure[:]) })
	return out
}

// ServingReady reports whether closure is known under authority hash and
// ServingReady.
func (g *ReadinessGate) ServingReady(closure record.UUID, hash record.Hash) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	e, ok := g.statuses[closure]
	return ok && e.hash == hash && e.status.Readiness().ServingReady
}

// Stepper is one closure's restart machine (*recovery.Machine).
type Stepper interface {
	Step(ctx context.Context) (recovery.Status, error)
}

// Reporter records one closure status under an authority hash:
// Replication.ReportReadiness (drivers) or ReadinessGate.Report (tests).
type Reporter func(record.Hash, recovery.Status) error

// RunRecovery steps m until SERVING, a hold, an error or no progress, as
// recovery.Machine.Run does, and reports every status under hash before the
// next step, so the gate never runs ahead of the machine. A refused report
// stops the run with that error: through Replication.ReportReadiness that
// includes every report after an install of another authority, so a driver
// of the old authority stops at its next step and never restores SERVING.
func RunRecovery(ctx context.Context, report Reporter, hash record.Hash, m Stepper) (recovery.Status, error) {
	var before recovery.Status
	for first := true; ; first = false {
		s, err := m.Step(ctx)
		if rerr := report(hash, s); rerr != nil {
			return s, rerr
		}
		if err != nil || s.Phase == recovery.Serving || s.Hold != recovery.Running || (!first && s == before) {
			return s, err
		}
		before = s
	}
}

// AttachReadiness makes g part of this lifetime's serving gate. It is
// attached once; attaching only narrows what is served. Readiness gating is
// what configures first-start formation (W1), so it also lets the
// Authorizer pass FormationVote frames (z45); without it they are denied.
func (r *Replication) AttachReadiness(g *ReadinessGate) error {
	if g == nil {
		return fmt.Errorf("normalnode: no readiness gate")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.gate != nil {
		return fmt.Errorf("normalnode: readiness gate closed or already attached")
	}
	r.gate = g
	r.auth.AdmitFormationVotes()
	return nil
}

// servingReadyLocked is the R22 part of readyLocked: without a gate (the
// default) it admits, as before R22. The status must be reported under the
// installed authority's hash (W1).
func (r *Replication) servingReadyLocked() error {
	if r.gate != nil && !r.gate.ServingReady(r.authority.Closure, r.hash) {
		return ErrNotServingReady
	}
	return nil
}

// ErrStaleAuthority refuses a readiness report for an authority that is not
// the installed one (W1).
var ErrStaleAuthority = errors.New("normalnode: readiness report for an authority that is not installed")

// ReportReadiness records s for the installed closure, only while hash is
// the installed authority's hash (W1; 8z4 review round 2). It runs under the
// lock Install holds, so a report from the old authority's driver either
// lands before the install, which then forgets it, or is refused after it:
// it can never restore SERVING under the new authority.
func (r *Replication) ReportReadiness(hash record.Hash, s recovery.Status) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.reportLocked(hash, s)
}

// ReportReadinessAt is ReportReadiness bound to one install: it is refused
// unless generation is still the latest Install (task 255 review round 1),
// so a report of an earlier install of the same authority cannot reopen the
// gate after a later one (ABA).
func (r *Replication) ReportReadinessAt(generation uint64, hash record.Hash, s recovery.Status) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if generation != r.generation {
		return fmt.Errorf("%w: install generation %d, latest %d", ErrStaleAuthority, generation, r.generation)
	}
	return r.reportLocked(hash, s)
}

func (r *Replication) reportLocked(hash record.Hash, s recovery.Status) error {
	switch {
	case r.gate == nil:
		return errReadinessOff
	case r.closed || r.authority == nil || r.hash != hash:
		return ErrStaleAuthority
	case s.Closure != r.authority.Closure:
		return fmt.Errorf("%w: closure %v is not the installed closure", ErrStaleAuthority, s.Closure)
	}
	return r.gate.Report(hash, s)
}

// InstalledAuthority returns the installed authority's closure and hash, or false
// with none: what a restart driver reports under.
func (r *Replication) InstalledAuthority() (record.UUID, record.Hash, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.authority == nil {
		return record.UUID{}, record.Hash{}, false
	}
	return r.authority.Closure, r.hash, true
}

// InstalledVolume returns volume as the installed authority has it and that
// authority's hash, or false without an authority that has it.
func (r *Replication) InstalledVolume(volume record.UUID) (v record.NormalVolume, hash record.Hash, ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.authority == nil {
		return v, hash, false
	}
	for _, v := range r.authority.Volumes {
		if v.Volume == volume {
			return v, r.hash, true
		}
	}
	return v, hash, false
}

// forgetStatusLocked forgets the gate's status of the installed closure and
// of closure unless hash is the authority already installed (8z4 review
// round 1, B1). A status describes a restart under one authority; after A's
// or B's incarnation, or anything else in the authority, changes it is
// stale, and Takeover.md (R17) closes every closure gate until the full
// transition (er3/fr3) reports again. Forgetting fails closed for any
// change, the first install included (a status reported before any
// authority was installed names none). Since W1 statuses are also keyed to
// the authority hash and ReportReadiness refuses any other hash, a report
// still in flight from a driver of the old authority cannot restore
// SERVING after the forget.
func (r *Replication) forgetStatusLocked(closure record.UUID, hash record.Hash) {
	if r.gate == nil || (r.authority != nil && r.hash == hash) {
		return
	}
	if r.authority != nil {
		r.gate.Forget(r.authority.Closure)
	}
	r.gate.Forget(closure)
}

// OwnerOriginReady reports whether A may complete owner-origin work: serving
// is admitted and a READY session with B exists. With the readiness gate,
// A's Ready no longer needs B (remote O+A completions need no B), so this is
// the separate owner-origin gate. Owner-origin writes are not wired yet
// (R20: no O = A loopback); it is observed only.
func (r *Replication) OwnerOriginReady() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.readyLocked(); err != nil {
		return err
	}
	if r.local != r.authority.Sequencer {
		return fmt.Errorf("%w: not the sequencer", ErrNotReady)
	}
	if !r.readyWithLocked(r.authority.OwnerPartner) {
		return fmt.Errorf("%w: no READY session with B %s", ErrNotReady, r.authority.OwnerPartner.Node)
	}
	return nil
}

// LocalGate admits this node's own frontend work (R22): the local origin's
// Submit and HandleGrant and the outgoing reads to A, each only while
// Replication.Ready holds at the call. It implements allorigin.Origin and
// allorigin.Reads. Admission is checked once per call, as GatedReads does;
// work admitted before the gate closes is not recalled.
type LocalGate struct {
	replication *Replication
	reads       Reads
}

// NewLocalGate gates the local origin and reads (A's read path) behind r.
func NewLocalGate(r *Replication, reads Reads) (*LocalGate, error) {
	if r == nil || reads == nil {
		return nil, fmt.Errorf("normalnode: incomplete local gate")
	}
	return &LocalGate{replication: r, reads: reads}, nil
}

// Submit hands one admitted request to the local origin.
func (g *LocalGate) Submit(ctx context.Context, req record.Request) (origin.Status, error) {
	o, err := g.replication.servingOrigin()
	if err != nil {
		return origin.Status{}, err
	}
	return o.Submit(ctx, req)
}

// HandleGrant hands A's grant to the local origin.
func (g *LocalGate) HandleGrant(ctx context.Context, frame []byte) error {
	o, err := g.replication.servingOrigin()
	if err != nil {
		return err
	}
	return o.HandleGrant(ctx, frame)
}

// Serve sends one READ_REQUEST to A.
func (g *LocalGate) Serve(ctx context.Context, request record.NormalControl) (record.NormalControl, error) {
	if err := g.replication.Ready(); err != nil {
		return record.NormalControl{}, err
	}
	return g.reads.Serve(ctx, request)
}

// servingOrigin returns the origin only while Ready holds.
func (r *Replication) servingOrigin() (*origin.Origin, error) {
	r.mu.Lock()
	if err := r.readyLocked(); err != nil {
		r.mu.Unlock()
		return nil, err
	}
	hash, s := r.hash, r.roles
	r.mu.Unlock()
	if s == nil {
		return nil, fmt.Errorf("%w: no origin role", ErrNotReady)
	}
	return s.originFor(hash)
}

// startReadiness builds the gate when o asks for one.
func (n *Node) startReadiness(o *ReadinessOptions) error {
	if o == nil {
		return nil
	}
	g := NewReadinessGate()
	if err := n.repl.AttachReadiness(g); err != nil {
		return err
	}
	n.readiness = g
	return nil
}

// Readiness returns the readiness gate, or nil when gating is off (the
// default).
func (n *Node) Readiness() *ReadinessGate { return n.readiness }
