package normalnode

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// The closure gate of the snapshot barrier (task 9b5;
// docs/spec/Backup-policy/03-stale-clients-restore-sn09-sn10.md). It exists only with
// ReplicationConfig.SnapshotGate; without it no request is checked.
//
// Admission is one point: Replication.Request, inside the stream lock, is the
// only caller of Machine.Submit. A request that finds a hold is answered BUSY
// and keeps its session, so the origins can still finish what was admitted
// before. Holds have owners. Admission is open while there is none, and each
// owner ends only its own.
type snapshotGate struct {
	mu         sync.Mutex
	holds      map[string]struct{}
	generation uint64        // of the last install
	changed    chan struct{} // capacity 1: an install happened
	draining   chan struct{} // capacity 1: held by the one running drain step
	partner    snapshotPartner
}

// Hold owners.
const (
	// holdInstall closes admission from every install until the barrier
	// service of that install has its pins (AdmitSnapshots).
	holdInstall = "install"
	holdBarrier = "snapshot-barrier"
	// holdCheckpoint is the checkpoint producer's (checkpoint.go).
	holdCheckpoint = "checkpoint"
)

// drainPoll spaces the drain steps: the origins' evidence moves the Machine
// between them, so a step only repeats what failed transiently.
const drainPoll = 5 * time.Millisecond

// ErrSnapshotAuthority reports that the install a snapshot call was made for
// is no longer the installed, permitted authority.
var ErrSnapshotAuthority = errors.New("normalnode: the authority of this barrier no longer holds")

// attachSnapshotGate turns the gate and the record exchange of A and B on,
// before the first install. carrier and promises may be nil.
func (r *Replication) attachSnapshotGate(carrier *SessionCarrier, promises *promise.Store) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.auth.AdmitSnapshotRecords()
	r.snapshot = &snapshotGate{holds: map[string]struct{}{holdInstall: {}}, changed: make(chan struct{}, 1), draining: make(chan struct{}, 1),
		partner: snapshotPartner{carrier: carrier, promises: promises, serving: make(chan struct{}, 1), waiting: map[record.UUID]chan record.SnapshotAnswer{}}}
}

// installed closes admission for a new install; it runs under the
// replication lock before anything of the earlier install changes.
func (g *snapshotGate) installed(generation uint64) {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.generation = generation
	g.holds[holdInstall] = struct{}{}
	select {
	case g.changed <- struct{}{}:
	default:
	}
}

func (g *snapshotGate) hold(owner string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.holds[owner] = struct{}{}
}

func (g *snapshotGate) end(owner string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.holds, owner)
}

func (g *snapshotGate) held(owner string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	_, ok := g.holds[owner]
	return ok
}

func (g *snapshotGate) closed() bool {
	if g == nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.holds) > 0
}

// refuse answers operation BUSY when admission is closed and reports whether
// it did. It runs inside serial.Sequence. An operation the Machine already
// has is not refused here: BUSY would deny an accepted request.
func (g *snapshotGate) refuse(ctx context.Context, cl *closure, to record.Launch, operation record.UUID) (sequencer.Event, bool, error) {
	if !g.closed() || cl.machine.InUse(operation) {
		return sequencer.Event{}, false, nil
	}
	err := cl.published.Reply(ctx, to, record.RequestReply{Operation: operation, State: replyBusy})
	return sequencer.Event{Kind: sequencer.Denied, Operation: operation, Code: fsapi.Busy}, true, err
}

// replyBusy is RequestReply's BUSY state (sequencer's replyBusy).
const replyBusy uint8 = 6

// SnapshotInstall names one install of an authority: what a barrier service
// is bound to. Generation differs for every install, the identical authority
// included.
type SnapshotInstall struct {
	Authority  record.NormalAuthority
	Generation uint64
}

// SnapshotInstalled returns the installed authority; ok is false without one
// or without the gate.
func (r *Replication) SnapshotInstalled() (in SnapshotInstall, ok bool) {
	a, _, generation, ok := r.installedAt()
	if r.snapshot == nil || !ok {
		return SnapshotInstall{}, false
	}
	return SnapshotInstall{Authority: a, Generation: generation}, true
}

// SnapshotChanged receives after every install, successful or not; nil
// without the gate.
func (r *Replication) SnapshotChanged() <-chan struct{} {
	if r.snapshot == nil {
		return nil
	}
	return r.snapshot.changed
}

// SnapshotCurrent returns nil while generation is the last install and its
// authority still permits this node: a promise that closes the authority, or
// a takeover that stops A's right, ends it before any install does.
func (r *Replication) SnapshotCurrent(generation uint64) error {
	leave, err := r.holdCurrent(generation)
	if err == nil {
		leave()
	}
	return err
}

// holdCurrent is SnapshotCurrent for a step that must not go on past a stop: the right of A is
// held until leave. A step that waits for the old roles to be released must not hold it.
func (r *Replication) holdCurrent(generation uint64) (leave func(), err error) {
	_, hash, now, ok := r.installedAt()
	if !ok || now != generation || r.auth.Permitted(r.local) == 0 {
		return nil, ErrSnapshotAuthority
	}
	leave, err = r.gateRight(hash)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrSnapshotAuthority, err)
	}
	return leave, nil
}

// SnapshotHolds returns who holds admission closed, sorted; none without the
// gate or while admission is open.
func (r *Replication) SnapshotHolds() []string {
	g := r.snapshot
	if g == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Sorted(maps.Keys(g.holds))
}

// AdmitSnapshots ends the install hold of generation, once its barrier
// service holds every pin. It does nothing after a later install.
func (r *Replication) AdmitSnapshots(generation uint64) {
	g := r.snapshot
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.generation == generation {
		delete(g.holds, holdInstall)
	}
}

// SnapshotGate is the closure gate of one install (barrier.Gate) for one hold
// owner; the zero owner is none.
type SnapshotGate struct {
	r          *Replication
	generation uint64
	owner      string
}

// SnapshotGate returns the barrier's gate for the install generation.
func (r *Replication) SnapshotGate(generation uint64) SnapshotGate {
	return SnapshotGate{r: r, generation: generation, owner: holdBarrier}
}

// Close stops admission at once and returns nil when A's Machine has no
// accepted work left. A request that waits for room in a full stream is not
// waited for: it gets BUSY, ungranted (Machine.DenyWaiting), as long as the
// owner's hold is in place. Nothing is submitted after that while the hold
// stays, so the cut cannot move. It returns when ctx ends, with the hold kept:
// a retry goes on draining. A poisoned Machine never drains.
func (s SnapshotGate) Close(ctx context.Context, id record.UUID) error {
	g := s.r.snapshot
	if g == nil {
		return errors.New("normalnode: no snapshot gate")
	}
	g.hold(s.owner)
	return s.drain(ctx, id)
}

// drain is Close once the owner's hold is in place.
func (s SnapshotGate) drain(ctx context.Context, id record.UUID) error {
	g := s.r.snapshot
	cl, err := s.r.snapshotClosure(s.generation, id)
	if err != nil {
		return err
	}
	for {
		drained, err := g.drainStep(ctx, cl, s.owner)
		if err != nil || drained {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("normalnode: accepted work is not drained: %w", ctx.Err())
		case <-time.After(drainPoll):
		}
	}
}

// Open ends the owner's hold and no other.
func (s SnapshotGate) Open(context.Context, record.UUID) error {
	if s.r.snapshot != nil {
		s.r.snapshot.end(s.owner)
	}
	return nil
}

// drainStep pumps cl once under the stream lock and reports whether it is
// quiescent. The lock cannot be waited for with a context, so the step runs
// in its own goroutine: when ctx ends the caller leaves, and the step, at
// most one at a time, finishes alone. The Machine gets a context that never
// ends, because a canceled ledger install poisons it.
func (g *snapshotGate) drainStep(ctx context.Context, cl *closure, owner string) (bool, error) {
	select {
	case g.draining <- struct{}{}:
	case <-ctx.Done():
		return false, fmt.Errorf("normalnode: a drain step still runs: %w", ctx.Err())
	}
	type result struct {
		drained bool
		err     error
	}
	out := make(chan result, 1)
	go func() {
		defer func() { <-g.draining }()
		var r result
		r.err = cl.sequence(context.WithoutCancel(ctx), func(ctx context.Context) error {
			for more := true; more; {
				if r.drained = cl.machine.Quiescent(); r.drained {
					return nil
				}
				_, err := cl.pump(ctx, record.UUID{})
				if errors.Is(err, sequencer.ErrPoisoned) {
					return err
				}
				if err != nil {
					return nil // transient: the next step repeats it
				}
				if !g.held(owner) {
					return nil // this step outlived its capture: nobody needs room now
				}
				// Each turn takes one request off a queue that gets no new one.
				if more, err = cl.machine.DenyWaiting(ctx); err != nil {
					return nil // the reply was lost, as any may be; the next step goes on
				}
			}
			r.drained = cl.machine.Quiescent()
			return nil
		})
		out <- r
	}()
	select {
	case r := <-out:
		return r.drained, r.err
	case <-ctx.Done():
		return false, fmt.Errorf("normalnode: accepted work is not drained: %w", ctx.Err())
	}
}

// StopSnapshots waits for a drain step that outlived its caller.
func (r *Replication) StopSnapshots() {
	if r.snapshot != nil {
		r.snapshot.draining <- struct{}{}
		<-r.snapshot.draining
	}
}

// snapshotClosure returns A's closure id for the install generation.
func (r *Replication) snapshotClosure(generation uint64, id record.UUID) (*closure, error) {
	a, hash, now, ok := r.installedAt()
	switch {
	case !ok || now != generation || a.Closure != id:
		return nil, ErrSnapshotAuthority
	case r.roles == nil:
		return nil, fmt.Errorf("%w: no role state attached", ErrNotReady)
	}
	return r.roles.closureFor(hash)
}

// SnapshotConflict reports why no barrier may start under the installed
// authority (barrier.Config.Conflict): this node is not a ready A with a READY
// session to B, a transition over the closure has not reached SERVING, or this
// node's producer has nothing to capture or has stopped for good. The last two would otherwise show only
// behind the closed gate, which then stays closed until the time for the cut ends.
func (n *Node) SnapshotConflict() error {
	if err := n.repl.OwnerOriginReady(); err != nil {
		return err
	}
	a, hash, _, ok := n.repl.installedAt()
	if !ok {
		return ErrSnapshotAuthority
	}
	runs := n.repl.roles != nil && n.repl.roles.cfg.runs != nil
	if err := n.snapshotTransition(a.Closure); err != nil || n.checkpoints == nil && !runs {
		return err
	}
	cl, err := n.repl.roles.closureFor(hash)
	if err != nil {
		return err
	}
	if _, ok := cl.published.Newest(); !ok {
		return errNothingPublished
	}
	if runs {
		return n.repl.runConflict()
	}
	n.checkpoints.mu.Lock()
	defer n.checkpoints.mu.Unlock()
	return n.checkpoints.contradiction // this producer publishes nothing any more
}

var errNothingPublished = errors.New("normalnode: nothing is published, so there is no cut to capture")

// SnapshotCurrent is what ends a running barrier (barrier.Config.Current): the
// install is no longer current (Replication.SnapshotCurrent), or a transition
// was attached over its closure and has not reached SERVING.
func (n *Node) SnapshotCurrent(in SnapshotInstall) error {
	if err := n.repl.SnapshotCurrent(in.Generation); err != nil {
		return err
	}
	return n.snapshotTransition(in.Authority.Closure)
}

// snapshotTransition reports an attached transition over closure id that has
// not reached SERVING.
func (n *Node) snapshotTransition(id record.UUID) error {
	n.mu.Lock()
	attached := slices.Clone(n.transitions)
	n.mu.Unlock()
	for _, a := range attached {
		if s := a.source.Status(); a.closure == id && s.State != "SERVING" {
			return fmt.Errorf("normalnode: a transition over the closure is %s", s.State)
		}
	}
	return nil
}
