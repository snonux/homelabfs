package normalnode

// Checkpoint producer (task fb5; docs/spec/Checkpoints-W3-producer.md). With
// ReplicationConfig.Checkpoints set, A publishes closure checkpoints of its
// installed authority: a loop when something new can be released, and
// Node.CheckpointCapturer for the snapshot barrier. Each capture:
//
//  1. takes the authority lease, so no retention pass and no change of the
//     authority runs meanwhile; a change cancels it;
//  2. archives the sealed instances of every listed stream, admission open, if that leaves
//     the free space that the journals need (archive_room.go);
//  3. closes the closure gate, drains, and takes K, the end of A's own stream
//     and the view's state at K from memory; then the loop opens the gate again;
//  4. reads A's own stream up to that end and the other origins' durable
//     copies, writes the baseline, and verifies the manifest over all of it
//     (closure.Capture);
//  5. publishes the manifest and moves the pointer (closurestore), if the
//     install still holds.
//
// It decides nothing about releasing: that is the retention lease's part.

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	ckpt "git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/snapshot/barrier"
)

const (
	defaultCheckpointInterval = time.Minute
	defaultCheckpointDrain    = 2 * time.Second
	// checkpointSlots is how many new slots alone justify a checkpoint: half
	// of what one manifest can list.
	checkpointSlots = 2048
	leasePoll       = 5 * time.Millisecond
)

// CheckpointOptions configures the checkpoint producer. Nil, the default,
// runs none; it needs Roles, SnapshotGate and Promises: without the promise
// floor a capture on a hung disk would keep a closed authority permitted.
//
// Backend holds closurestore's directory. Streams returns the complete
// obligation inventory beside A's current own stream: for every admitted node
// at least one stream (an origin that wrote nothing has an empty one), and
// A's own streams of earlier lifetimes. Each source is A's durable copy, open
// and shared, and excluded from trims by the authority lease. Promise returns
// the latest promise of the authority's lineage, nil if there is none: the
// producer cannot know it. Interval spaces the loop (zero: one minute). Drain
// bounds how long one pass of the loop keeps admission closed (zero: 2 s). Space asks for the
// free space of the file system that holds the journals and Backend. Report, if set, gets the
// end of every pass of the loop, nil for a good one, and ErrCheckpointLate for one that takes
// longer than 30 s; it must not block. In a daemon Backend must not share a lock with the
// journals' backend, as for ClientCheckpoints.
type CheckpointOptions struct {
	// FromCatchUp binds Streams and Promise to this node on startup.
	// It excludes caller-supplied evidence and retention leases, and
	// lets the node look for earlier data before every install (takeJournal).
	FromCatchUp bool
	Backend     closurestore.Backend
	Streams     func(context.Context, record.NormalAuthority) ([]CheckpointStream, error)
	Promise     func(context.Context, record.NormalAuthority) (*record.NormalRef, error)
	Space       SpaceSource
	Interval    time.Duration
	Drain       time.Duration
	Report      func(error)
	// Leaser, if set, gives out this producer's checkpoints as retention leases.
	Leaser *CheckpointLeaser
}

// CheckpointStream is one origin stream with A's durable copy of it.
type CheckpointStream struct {
	Stream record.OriginStream
	Source CheckpointSource
}

// CheckpointSource is the part of segment.OriginSource a capture reads.
type CheckpointSource interface {
	closurestore.Instances
	Cursor(context.Context, *record.NormalRef) (*segment.OriginCursor, error)
	Anchors() []segment.OriginAnchor
}

// CheckpointObservation is the producer's state. Published counts the loop's
// and the barrier's checkpoints; Current is the last one's digest. Err is of
// the loop's last pass; a pass with nothing to publish has none.
// ChangesWaiting is RetentionObservation's: changes of the authority that wait
// for the lease, for a capture on a hung disk as long as that hangs.
//
// Since is when the pass under way began (zero between passes).
//
// Only the producer beside clients sets the rest: Current is then the store's own
// answer, Proven is the checkpoint that this lifetime read back from the disk and
// ProvenCut its slot (zero if none). Kept is why the last pass that wanted to retire claims took none
// (client_retire.go), nil once one did.
type CheckpointObservation struct {
	Passes, Published uint64
	Current           record.Hash
	Err               error
	ChangesWaiting    int
	Proven            record.Hash
	ProvenCut         uint64
	Since             time.Time
	Kept              error
}

var (
	errCheckpointLineage = errors.New("normalnode: the published checkpoint is of an authority that this one did not come of")
	errCheckpointClosed  = errors.New("normalnode: the checkpoint producer is closed")
	errCheckpointIdle    = errors.New("normalnode: nothing new to checkpoint")
)

type checkpointer struct {
	o         CheckpointOptions
	r         *Replication
	ctx       context.Context // ends every capture
	cancel    context.CancelFunc
	done      chan struct{} // the loop returned
	closeOnce sync.Once
	drained   func() // tests only: the gate is closed and drained
	// turn is one pass of the loop under the authority lease: gated, or
	// besideClients (client_checkpoint.go).
	turn func(context.Context) error
	// besideClients only: how many new slots make a checkpoint due, and how long
	// a capture waits for the copies on A's disk.
	slots    uint64
	copyWait time.Duration
	filler   func() *copyFiller // for the copies that stay behind (copy_fill.go), or nil
	// The loops only (client_checkpoint_loop.go): when a pass is late, who hears
	// of it, and whether the last pass began to write. telling orders the reports.
	limit   time.Duration
	report  func(error)
	telling sync.Mutex
	began   bool
	// diskFailed: the last pass failed on the store's disk. attempt is the last
	// capture beside clients (checkpointID).
	diskFailed bool
	attempt    checkpointAttempt
	// owes: a snapshot set held the gate, or captured, since the last turn. The loop makes one up right behind the release.
	owes atomic.Bool
	// unretired: a set, or a turn that kept the claims or failed, proved a checkpoint, and no turn since then took its claims out of the view.
	// before is the slot that was proven then (unproven). Both under mu.
	unretired bool
	before    uint64

	// The authority lease guards these: every capture holds it.
	wrote bool // the capture under way began to write (pass)
	store *closurestore.Store
	of    [2]record.UUID // store's cluster and closure
	// decoded are the claim artifacts that this producer has checked (version 2 only).
	// They outlive the store: their names are the hashes of their bytes. The memory is
	// counted with the answers table (answerBytes).
	decoded baseline.Decoded
	// known is what the last store knew, for the next one; list are the claim artifacts of
	// the current checkpoint (client_checkpoint_heal.go).
	known closurestore.Known
	list  claimList
	// seen is what the passes beside clients read of the streams (client_checkpoint_marks.go).
	seen streamsSeen
	// back is what prove read in the pass under way, and contradiction the end of this
	// producer: both only for the retirement (client_retire.go).
	back          freshRead
	contradiction error
	kept          error  // why the pass under way took no claim, if a later one may (errKept)
	keptAt        uint64 // the newest slot when passes began to keep the claims, and how
	keptPasses    int    // many of them there were since (keptAgain)

	mu       sync.Mutex // guards the fields below; never held across disk work
	obs      CheckpointObservation
	pressed  uint64 // the slot that roomLow last asked for a pass at
	looked   uint64 // the newest slot when the last pass began that left nothing to try
	returns  int    // of nodes with their data (cameBack)
	closed   bool
	captures sync.WaitGroup // the barrier's, and the calls of the leaser
}

func (n *Node) startCheckpoints(c ReplicationConfig) error {
	if c.Client != nil && c.Client.Checkpoints != nil {
		return n.startClientCheckpoints(c)
	}
	if c.Checkpoints == nil {
		return nil
	}
	o, err := n.bindGatedInventory(c)
	if err != nil {
		return err
	}
	p, err := newCheckpointer(n.repl, o)
	if err != nil {
		return err
	}
	if c.Promises == nil {
		return errors.New("the checkpoint producer needs the promise floor")
	}
	n.checkpoints = p
	n.services = append(n.services, p)
	go p.run(p.ctx)
	return nil
}

func newCheckpointer(r *Replication, o CheckpointOptions) (*checkpointer, error) {
	switch {
	case r.snapshot == nil || r.roles == nil:
		return nil, errors.New("the checkpoint producer needs role state and the snapshot gate")
	case o.Backend == nil || o.Streams == nil || o.Promise == nil || o.Space == nil || o.Interval < 0 || o.Drain < 0:
		return nil, errors.New("invalid checkpoint configuration")
	}
	if o.Interval == 0 {
		o.Interval = defaultCheckpointInterval
	}
	if o.Drain == 0 {
		o.Drain = defaultCheckpointDrain
	}
	p := &checkpointer{o: o, r: r, limit: clientPassLimit, report: o.Report, done: make(chan struct{})}
	p.turn = p.gated
	p.ctx, p.cancel = context.WithCancel(context.Background())
	if o.Leaser != nil {
		if err := o.Leaser.bind(p); err != nil {
			return nil, err
		}
	}
	return p, nil
}

// run is the loop. As in runBeside a failure that began to write doubles the pause.
func (p *checkpointer) run(ctx context.Context) {
	defer close(p.done)
	for failures := 0; ; {
		select {
		case <-ctx.Done():
			return
		case <-time.After(p.o.Interval << min(failures, checkpointBackoff)):
		}
		err := p.timed(ctx)
		if failures++; err == nil || !p.began {
			failures = 0
		}
	}
}

// passed records the end of one pass of the loop. A failure that a node's return explains says
// nothing about the next pass: it gave way to the return, or it began before that ended. The
// clients then still wait for room, they get no NoSpace.
func (p *checkpointer) passed(err error, returns int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err != nil && (returns != p.returns || errors.Is(err, errReturning)) {
		p.pressed = 0                 // a full view asks for the next one at once
		if p.obs.Err == errPassLate { // of this pass, which has ended
			p.obs.Err = nil
		}
		return
	}
	p.obs.Passes++
	p.obs.Err = err
	if err == nil && p.kept == nil && !p.owes.Load() { // one that kept the claims (keptAgain) gave the view nothing
		p.unretired = false
	}
}

// cameBack is the end of a node's return. What failed while the node was away, for want of
// its frames or of a moment between two slots, may work now.
func (p *checkpointer) cameBack() {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.returns++
	p.pressed = 0
	if p.obs.Err != errPassLate || p.obs.Since.IsZero() { // else one hangs, and that goes on
		p.obs.Err = nil
	}
}

// startsOver is for an A that stays over a takeover (task n15). The slots of the new authority count from 1 again, and all that this producer
// noted about slots, claims and copies was of the old one. The caller has the authority lease, so no pass works on any of it; one that lost the
// lease can still have to tell its end, which counts as that of a pass that gave way (returns). A contradiction stays: it is about the
// memory of this process, not about an authority.
func (p *checkpointer) startsOver() {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.returns++
	p.pressed, p.looked, p.unretired, p.before = 0, 0, false, 0
	p.keptAt, p.keptPasses = 0, 0
	p.obs.Proven, p.obs.ProvenCut, p.obs.Err, p.obs.Kept = record.Hash{}, 0, nil, nil
}

// Close cancels the captures in flight, the barrier's included, refuses new
// ones and waits. A publication stops before its next rename, never between a
// rename and its sync.
func (p *checkpointer) Close() (err error) {
	p.closeOnce.Do(func() {
		p.mu.Lock()
		p.closed = true
		p.mu.Unlock()
		p.cancel()
		<-p.done
		p.captures.Wait()
		p.r.StopSnapshots()
		err = p.closeStore()
	})
	return err
}

// CheckpointObservation returns the producer's state; false when it is off
// (the default).
func (n *Node) CheckpointObservation() (CheckpointObservation, bool) {
	if n.checkpoints == nil {
		return CheckpointObservation{}, false
	}
	p := n.checkpoints
	p.mu.Lock()
	defer p.mu.Unlock()
	o := p.obs
	o.ChangesWaiting = p.r.lease.waiting()
	return o, true
}

// CheckpointCapturer captures for a snapshot barrier of the install
// generation, whose gate the barrier holds. The gated producer always publishes a
// new checkpoint, and the one beside clients unless the current one has every slot
// (setCapture). With transactions it is a start at the last slot (run_snapshot.go). Without a producer it is nil.
func (n *Node) CheckpointCapturer(generation uint64) barrier.Capturer {
	if n.repl == nil {
		return nil
	}
	if n.repl.snapshot != nil && n.repl.roles != nil && n.repl.roles.cfg.runs != nil && n.repl.roles.cfg.runs.starts != nil {
		return runCapturer{n, generation}
	}
	if n.checkpoints == nil || n.repl.snapshot == nil {
		return nil
	}
	return checkpointCapturer{n.checkpoints, generation}
}

type checkpointCapturer struct {
	p          *checkpointer
	generation uint64
}

func (c checkpointCapturer) Capture(ctx context.Context, id record.UUID) (out barrier.Capture, err error) {
	ctx, end, err := c.p.begin(ctx)
	if err != nil {
		return out, err
	}
	defer end()
	err = c.p.leased(ctx, func(ctx context.Context) error {
		a, hash, generation, ok := c.p.r.installedAt()
		if !ok || generation != c.generation || a.Closure != id {
			return ErrSnapshotAuthority
		}
		if c.p.slots > 0 {
			out, err = c.p.setCapture(ctx, a, hash, generation)
			return err
		}
		e, err := c.p.prepare(ctx, a, generation, holdBarrier)
		if err != nil {
			return err
		}
		out, err = c.p.r.SnapshotCapturer(generation, e).Capture(ctx, id)
		return err
	})
	return out, err
}

// begin registers a capture of the barrier or a call of the leaser: Close ends
// its context and waits for end.
func (p *checkpointer) begin(ctx context.Context) (_ context.Context, end func(), err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, nil, errCheckpointClosed
	}
	p.captures.Add(1)
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(p.ctx, cancel)
	return ctx, func() { stop(); cancel(); p.captures.Done() }, nil
}

// leased runs f under the authority lease. It waits for a retention pass or
// another capture, but not for a change of the authority: that refuses.
func (p *checkpointer) leased(ctx context.Context, f func(context.Context) error) (err error) {
	for {
		held, release, err := p.r.lease.take(ctx)
		if err == nil {
			defer release()
			err = f(held)
			if cause := context.Cause(held); err != nil && errors.Is(cause, errAuthorityChange) {
				err = fmt.Errorf("%w: %w", cause, err)
			}
			return err
		}
		if !errors.Is(err, errAuthorityLeased) {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%w: %w", err, ctx.Err())
		case <-time.After(leasePoll):
		}
	}
}

// pass is one turn of the loop. Whether it began to write it reads under the lease: the
// captures of a barrier note the same for themselves.
func (p *checkpointer) pass(ctx context.Context) error {
	p.began = false
	err := p.leased(ctx, func(ctx context.Context) error {
		p.wrote = false
		err := p.turn(ctx)
		p.began = p.wrote
		return err
	})
	if errors.Is(err, errCheckpointIdle) {
		return nil
	}
	return err
}

// gated is the turn that closes the gate. A node that is not A has nothing to
// do. While a barrier holds the gate the turn publishes nothing: the storage
// snapshots of its set must find the checkpoint of its CUT as the current one. A
// barrier that takes the gate later captures after this turn, since it needs the
// lease that the turn has.
func (p *checkpointer) gated(ctx context.Context) error {
	if p.r.snapshot.held(holdBarrier) {
		return errCheckpointIdle
	}
	a, hash, generation, ok := p.r.installedAt()
	if !ok || a.Sequencer != p.r.local {
		return errCheckpointIdle
	}
	cl, err := p.r.roles.closureFor(hash)
	if err != nil {
		return err
	}
	k, ok := cl.published.Newest()
	if !ok {
		return errCheckpointIdle
	}
	e, err := p.prepare(ctx, a, generation, holdCheckpoint)
	if err != nil {
		return err
	}
	if !e.useful(k) {
		return errCheckpointIdle
	}
	return p.capture(ctx, e)
}

// capture closes the gate for the shortest time a capture allows: e opens it
// as soon as the state at K is in hand, before any disk is read or written,
// and it is open again after Drain whatever hangs. What the capture had not
// taken by then it refuses to take at an open gate.
func (p *checkpointer) capture(ctx context.Context, e *checkpointEvidence) error {
	gate := SnapshotGate{r: p.r, generation: e.generation, owner: holdCheckpoint}
	p.r.snapshot.hold(holdCheckpoint)
	e.captured = openAfter(p.o.Drain, func() { p.r.snapshot.end(holdCheckpoint) })
	defer e.captured()
	drain, cancel := context.WithTimeout(ctx, p.o.Drain)
	defer cancel()
	if err := gate.drain(drain, e.a.Closure); err != nil {
		return err
	}
	if p.drained != nil {
		p.drained()
	}
	_, err := p.r.capturer(gate, e).Capture(ctx, e.a.Closure)
	return err
}

// openAfter returns a function that runs end once; after d it has run anyway.
func openAfter(d time.Duration, end func()) func() {
	once := sync.OnceFunc(end)
	t := time.AfterFunc(d, once)
	return func() { t.Stop(); once() }
}

// open returns the closure's store. One left uncertain by a failed rename is
// opened again, which syncs and verifies what it finds. The caller holds the
// authority lease.
func (p *checkpointer) open(ctx context.Context, a record.NormalAuthority) (*closurestore.Store, error) {
	of := [2]record.UUID{a.Cluster, a.Closure}
	if p.store != nil && p.of == of {
		if _, _, err := p.store.Current(); err == nil {
			return p.store, nil
		}
	}
	if err := p.closeStore(); err != nil {
		return nil, err
	}
	if p.of != of {
		p.decoded, p.known, p.list = baseline.Decoded{}, closurestore.Known{}, claimList{}
	}
	s, err := p.openStore(ctx, a)
	if err != nil {
		p.wrote = true // it may have been making the store
		return nil, err
	}
	p.store, p.of = s, of
	return s, nil
}

// closeStore gives the store's directory back. The caller holds the authority
// lease, or is Close after the last capture.
func (p *checkpointer) closeStore() error {
	if p.store == nil {
		return nil
	}
	s := p.store
	p.store, p.known = nil, s.Known()
	return s.Close()
}

// checkpointEvidence is one capture's SnapshotEvidence.
type checkpointEvidence struct {
	p          *checkpointer
	a          record.NormalAuthority
	generation uint64
	hold       string // whose hold closes the gate
	store      *closurestore.Store
	current    *closurestore.Checkpoint // of this authority, or nil
	// before is the last one of an authority that this one came of, where this node was the sequencer: the first checkpoint
	// of this authority follows it by name, and takes nothing from it. Nil once current is set.
	before   *closurestore.Checkpoint
	own      CheckpointStream
	others   []CheckpointStream
	archive  []record.ArchiveRef
	captured func() // the state at K is in hand
	state    logicalview.RecoveryState
	// Version 2 only (client_checkpoint_claims.go): the claims that this checkpoint
	// writes, and the ranges that it names.
	fresh  []logicalview.Claim
	ranges []baseline.Range
	// leave is what the view may give up once this checkpoint is proven, or nil.
	leave *retirement
}

// prepare opens the store, checks the inventory and archives what is sealed.
// It runs before K is read, so an archive never passes the view's end; what is
// sealed meanwhile is the next checkpoint's.
func (p *checkpointer) prepare(ctx context.Context, a record.NormalAuthority, generation uint64, hold string) (*checkpointEvidence, error) {
	e, err := p.gather(ctx, a, generation)
	if err != nil {
		return nil, err
	}
	e.hold = hold
	return e, e.archiveAll(ctx)
}

// gather opens the store and checks the inventory. The caller holds the
// authority lease, under which the result stays true.
func (p *checkpointer) gather(ctx context.Context, a record.NormalAuthority, generation uint64) (*checkpointEvidence, error) {
	if err := p.r.SnapshotCurrent(generation); err != nil {
		return nil, err // a promise closes an authority that stays installed
	}
	cl, err := p.r.snapshotClosure(generation, a.Closure)
	if err != nil {
		return nil, err
	}
	e := &checkpointEvidence{p: p, a: a, generation: generation, captured: func() {}}
	if e.store, err = p.open(ctx, a); err != nil {
		return nil, err
	}
	if cur, ok, err := e.store.Current(); err != nil {
		return nil, err
	} else if ok {
		switch {
		case cur.Manifest.Authority == cl.hash:
			e.current = &cur
		case p.r.roles.succeeds(cl.hash).follows(cur.Manifest.Authority) && cur.Manifest.Cut.Slot.Authority == cur.Manifest.Authority:
			e.before = &cur
		default:
			return nil, errCheckpointLineage
		}
	}
	source, ok := cl.source.source.(CheckpointSource)
	if !ok {
		return nil, errors.New("normalnode: A's journal cannot be archived")
	}
	e.own = CheckpointStream{Stream: cl.serial.Stream(), Source: source}
	var unfilled error
	if !p.setHolds() { // a set waits for no copy: the gate is closed to all writes
		unfilled = e.awaitNew(ctx, cl)
	}
	if e.others, err = p.o.Streams(ctx, a); err != nil {
		return nil, err
	}
	if lost := e.uncovered(); lost != nil {
		p.copiesRead(ctx, time.Time{}, lost) // the status names it, whatever complete says first
	}
	if err := e.complete(); err != nil {
		return e, cmp.Or(unfilled, err) // that one says why, and what helps
	}
	return e, nil
}

func (e *checkpointEvidence) streams() []CheckpointStream {
	return append([]CheckpointStream{e.own}, e.others...)
}

// complete requires a stream of every admitted node, and every stream of the
// current checkpoint again: one that went missing is not one that ended. A node that a
// takeover gave up may never come back, and has no change under the successor if it does. So nobody waits
// for its stream; one that is there counts. The fourth node can have changes (claimLocked). Without its
// stream the capture then fails at the first slot of it, for want of its frames. Without its producer p an inventory knows of no takeover.
func (e *checkpointEvidence) complete() error {
	nodes := map[record.UUID]bool{}
	for _, s := range e.streams() {
		if s.Source == nil {
			return fmt.Errorf("normalnode: no copy of the stream of origin %s", s.Stream.Origin)
		}
		nodes[s.Stream.Origin] = true
	}
	for _, node := range e.a.Admitted {
		if !nodes[node] && (e.p == nil || !e.p.r.gaveUp(node)) {
			return fmt.Errorf("normalnode: the inventory has no stream of admitted node %s", node)
		}
	}
	return e.uncovered()
}

// uncovered names a stream that the current checkpoint covers and the inventory lacks.
func (e *checkpointEvidence) uncovered() error {
	if e.current == nil {
		return nil
	}
	listed := map[record.OriginStream]bool{}
	for _, s := range e.streams() {
		listed[s.Stream] = s.Source != nil
	}
	for _, c := range e.current.Manifest.Sources {
		if !listed[c.Stream] {
			return fmt.Errorf("normalnode: the inventory lacks a stream of origin %s that the current checkpoint covers", c.Stream.Origin)
		}
	}
	return nil
}

// archiveAll writes what is sealed and not archived yet. Before the first byte it asks whether
// there is room for all of it, also when nothing is new: the baseline takes room too. It asks
// again before each artifact, since the journals grow meanwhile.
func (e *checkpointEvidence) archiveAll(ctx context.Context) error {
	if err := e.roomForAll(ctx); err != nil {
		return err
	}
	e.store.LimitRoom(e.p.askRoom)
	for _, s := range e.streams() {
		refs, err := e.store.Archive(ctx, s.Stream, s.Source)
		if err != nil {
			return fmt.Errorf("normalnode: archive of origin %s: %w", s.Stream.Origin, err)
		}
		e.archive = append(e.archive, refs...)
	}
	return nil
}

// useful reports whether a checkpoint at k would add anything: the first one,
// a sealed instance the current one does not archive, many new slots, or a
// stream the current one does not list, without which no trim accepts it.
func (e *checkpointEvidence) useful(k record.SelectedRef) bool {
	if e.current == nil {
		return true
	}
	m := e.current.Manifest
	unlisted := func(s CheckpointStream) bool {
		return !slices.ContainsFunc(m.Sources, func(c record.SourceCut) bool { return c.Stream == s.Stream })
	}
	return slices.ContainsFunc(e.streams(), unlisted) || k.Slot.Serial-m.Cut.Slot.Serial >= checkpointSlots ||
		slices.ContainsFunc(e.archive, func(a record.ArchiveRef) bool { return !slices.Contains(m.Archive, a) })
}

// Streams takes the view's state and asks afterwards whether the gate was still
// closed: at an open one a request may have changed the view meanwhile. Then it
// opens the gate and reads the others' durable copies, which only grow.
func (e *checkpointEvidence) Streams(ctx context.Context, cut SnapshotCut) ([]ckpt.Stream, error) {
	cl, err := e.p.r.snapshotClosure(e.generation, e.a.Closure)
	if err != nil {
		return nil, err
	}
	if e.state, err = e.settled(ctx, cl, cut.Cut); err != nil {
		return nil, fmt.Errorf("normalnode: A's view at the cut: %w", err)
	}
	if !e.p.r.snapshot.held(e.hold) {
		return nil, errors.New("normalnode: the gate opened before A's view was taken")
	}
	e.captured()
	left := maxSnapshotOwnBytes
	var out []ckpt.Stream
	for _, s := range e.others {
		stream, size, err := readCopy(ctx, s, left)
		if err != nil {
			return nil, err
		}
		left -= size
		out = append(out, stream)
	}
	return out, nil
}

// settled is the view's state at the cut. A client's read pins its version and holds a
// handle for a moment, so it is waited for as long as the gate is held.
func (e *checkpointEvidence) settled(ctx context.Context, cl *closure, cut record.SelectedRef) (logicalview.RecoveryState, error) {
	for {
		state, err := cl.view.CheckpointState(ctx, cut)
		if err == nil && len(state.Handles) > 0 && e.p.r.roles.cfg.planner != nil {
			err = errCutHandle
		}
		if !errors.Is(err, fsapi.Busy) || !e.p.r.snapshot.held(e.hold) {
			return state, err
		}
		select {
		case <-ctx.Done():
			return state, err
		case <-time.After(cutPoll):
		}
	}
}

// readCopy reads a copy's durable frames from its base to its end.
func readCopy(ctx context.Context, s CheckpointStream, limit int) (ckpt.Stream, int, error) {
	out := ckpt.Stream{Stream: s.Stream, Anchor: firstOf(s)}
	size := 0
	err := eachFrame(ctx, s, func(raw []byte, _ record.NormalRef) (bool, error) {
		if size += len(raw); size > limit {
			return false, fmt.Errorf("the copies exceed %d bytes", maxSnapshotOwnBytes)
		}
		out.Frames = append(out.Frames, raw)
		return true, nil
	})
	if err != nil {
		return out, 0, fmt.Errorf("normalnode: copy of origin %s: %w", s.Stream.Origin, err)
	}
	return out, size, nil
}

// firstOf is the sequence at which the durable frames of s begin.
func firstOf(s CheckpointStream) uint64 {
	if as := s.Source.Anchors(); len(as) > 0 {
		return as[len(as)-1].First
	}
	return 1
}

// eachFrame hands the durable frames of s to do, until it says false or they end.
func eachFrame(ctx context.Context, s CheckpointStream, do func(raw []byte, ref record.NormalRef) (more bool, err error)) error {
	return eachFrameBehind(ctx, s.Source, nil, do)
}

// eachFrameBehind is eachFrame behind the frame after, or from the first one if that is nil.
func eachFrameBehind(ctx context.Context, src CheckpointSource, after *record.NormalRef, do func(raw []byte, ref record.NormalRef) (more bool, err error)) error {
	cursor, err := src.Cursor(ctx, after)
	if err != nil {
		return err
	}
	return eachFrameFrom(ctx, cursor, do)
}

// eachFrameFrom is eachFrame from where cursor is.
func eachFrameFrom(ctx context.Context, cursor *segment.OriginCursor, do func(raw []byte, ref record.NormalRef) (more bool, err error)) error {
	for more := true; more; {
		if err := ctx.Err(); err != nil {
			return err
		}
		raw, ref, err := cursor.Next(ctx)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if more, err = do(raw, ref); err != nil {
			return err
		}
	}
	return nil
}

// checkpointAttempt is one capture: its cut, the checkpoint before and the ID.
type checkpointAttempt struct {
	cut    record.SelectedRef
	before record.Hash
	id     record.UUID
}

// checkpointID makes the ID of a checkpoint at cut. Beside clients a repeated try
// for the same cut after the same checkpoint gets the same one: a broken disk is
// tried every few seconds while the view is full, and with a new ID each try could
// leave one more manifest.
func (e *checkpointEvidence) checkpointID(cut record.SelectedRef) (id record.UUID, err error) {
	now := checkpointAttempt{cut: cut}
	if c := e.follows(); c != nil {
		now.before = c.Digest
	}
	if last := e.p.attempt; e.p.slots > 0 && last.id != id && last.cut == now.cut && last.before == now.before {
		return last.id, nil
	}
	if _, err := rand.Read(id[:]); err != nil {
		return id, err
	}
	id[6], id[8] = id[6]&0x0f|0x40, id[8]&0x3f|0x80
	now.id = id
	e.p.attempt = now
	return id, nil
}

// follows is the checkpoint that the next one names as the one before it.
func (e *checkpointEvidence) follows() *closurestore.Checkpoint {
	if e.current == nil {
		return e.before
	}
	return e.current
}

// Meta writes the baseline and names it, the archives and the chain's anchors.
func (e *checkpointEvidence) Meta(ctx context.Context, view ckpt.View) (ckpt.Meta, error) {
	meta := ckpt.Meta{Archive: e.archive, Anchors: map[record.OriginStream]uint64{}}
	var err error
	if meta.Checkpoint, err = e.checkpointID(view.Cut); err != nil {
		return meta, err
	}
	if c := e.follows(); c != nil {
		meta.Predecessor = &c.Manifest
	}
	if meta.Promise, err = e.p.o.Promise(ctx, e.a); err != nil {
		return meta, err
	}
	for _, v := range view.Streams {
		if meta.Anchors[v.Stream], err = e.anchor(ctx, v); err != nil {
			return meta, err
		}
	}
	b, err := baseline.New(e.a, e.state)
	if err != nil {
		return meta, err
	}
	if len(e.fresh) > 0 {
		e.p.wrote = true
		if b, err = e.putClaims(ctx, b); err != nil {
			return meta, err
		}
	}
	raw, sections, err := b.Encode()
	if err != nil {
		return meta, err
	}
	meta.Catalog, meta.Payload, meta.Ledgers = sections.Catalog, sections.Payload, sections.Ledgers
	e.p.wrote = true
	meta.Baseline, err = e.store.Put(ctx, raw)
	return meta, err
}

// anchor is the first sequence of v the checkpoint chain archives: the
// chain's own once frames were released, which then must be archived up to
// the first one v still has.
func (e *checkpointEvidence) anchor(ctx context.Context, v ckpt.Stream) (uint64, error) {
	if e.current == nil {
		return v.Anchor, nil
	}
	i := slices.IndexFunc(e.current.Manifest.Sources, func(c record.SourceCut) bool { return c.Stream == v.Stream })
	if i < 0 || v.Anchor <= e.current.Manifest.Sources[i].Anchor {
		return v.Anchor, nil
	}
	ok, err := e.store.Archived(ctx, v.Stream, v.Anchor-1)
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, fmt.Errorf("normalnode: frames of origin %s below %d are gone, and the checkpoint chain does not archive them", v.Stream.Origin, v.Anchor)
	}
	return e.current.Manifest.Sources[i].Anchor, nil
}

// Publish makes the captured checkpoint current, if the install it was
// captured for still holds right before the pointer moves. The right of A is held until the
// pointer is durable, so none moves after a takeover drained that right.
func (e *checkpointEvidence) Publish(ctx context.Context, digest record.Hash, manifest []byte) error {
	m, err := record.DecodeClosureCheckpoint(manifest)
	if err != nil {
		return err
	}
	c, err := e.store.Publish(ctx, m, func() (func(), error) { return e.p.r.holdCurrent(e.generation) }, e.claimArtifacts()...)
	if err != nil {
		return err
	}
	if c.Digest != digest {
		return errors.New("normalnode: the published checkpoint has another digest")
	}
	if len(e.ranges) > 0 {
		e.p.list = claimList{of: digest, cut: m.Cut, ranges: e.ranges}
	}
	e.p.mu.Lock()
	defer e.p.mu.Unlock()
	e.p.obs.Published++
	e.p.obs.Current = digest
	return nil
}
