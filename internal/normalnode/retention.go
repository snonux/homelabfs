package normalnode

// Daemon retention GC (task 105, W3;
// docs/spec/Checkpoints-W3-daemon-retention.md). With
// ReplicationConfig.Retention set, Start runs a loop that trims this node's
// own origin stream with retention.Trim. Each pass:
//
//  1. holds the installed authority (authorityLease), takes a fresh
//     all-category lease (E4) and the evidence gathered under it, and verifies
//     the closure checkpoint against that authority;
//  2. stops the delivery passes and derives the replica floors from the same
//     durable checkpoints they use;
//  3. calculates the eleven floors (retention.Calculate, GrantFor) and the
//     prefix the checkpoint's archive covers;
//  4. has the lease check the archived bytes, then trims with every other
//     append excluded, and reopens the shared source.
//
// Missing evidence retains: no authority, an unlisted replica, an unsurveyed
// category, an unresolved grant or a checkpoint that does not verify each
// block the pass, which reports why and is retried. The first pass that finds
// a releasable prefix usually only writes the release frame; a later one
// unlinks, once every replica's durable checkpoint reaches that frame.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	ckpt "git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/delivery"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/retention"
	"git.buetow.org/homelabfs/internal/vfs"
)

const (
	// defaultRetentionInterval spaces the GC passes; each rereads the retained
	// journal after a trim, so it is far slower than delivery.
	defaultRetentionInterval = time.Minute
	defaultReleaseTimeout    = 10 * time.Second
)

// RetentionOptions configures the retention GC of one own origin stream. Nil,
// the default, runs none. Stream must be this node's own and among the
// delivery loop's Held; its source is shared with that loop and trimmed on
// Backend. Journal is this node's current origin journal ID, and Stream must
// be of it (an earlier journal's stream is refused); with Roles set it must
// also be theirs. Intents/IntentDir is an existing private directory outside
// every stream directory for the reclaim intents; those of earlier releases
// are retired when Intents can list it (segment.Backend). No other trim may
// use Backend. From the start on the source refuses new work that would leave
// no room for open grants, release frames and receiver checkpoints
// (segment.ReserveRelease). The start is refused only when the instances are too
// few or too small for a stream without peers. It holds room for checkpoints of
// every other node in S of the installed authority and of each of their streams,
// follows every install, and takes no new work while none is installed, or
// while the limits do not allow that room (Reserve.NoCheckpoints); the node
// starts all the same. The source stays like that when
// the start fails later or the node closes: open it anew to use it without
// retention. Exclusive runs its argument while every other append to the source is excluded: a trim appends
// a release frame at the next free sequence. WindowFrames keeps that many frames more
// than any category needs. Interval spaces the passes (zero: one minute).
// ReleaseTimeout bounds RetentionLease.Release (zero: 10 s).
type RetentionOptions struct {
	Stream         record.OriginStream
	Journal        record.UUID
	Backend        segment.Backend
	Intents        vfs.FS
	IntentDir      string
	Leases         RetentionLeaser
	Exclusive      func(ctx context.Context, trim func() error) error
	WindowFrames   uint64
	Interval       time.Duration
	ReleaseTimeout time.Duration
	// Records lets snapshot records go that it holds; nil keeps them all.
	Records SnapshotRecords
}

// RetentionLeaser takes a fresh E4 lease of a volume. It must refuse rather
// than wait for long: the pass is retried. The pass already holds the installed
// authority, so Acquire must not install one; ctx ends when somebody wants to.
type RetentionLeaser interface {
	Acquire(ctx context.Context, volume record.UUID) (RetentionLease, error)
}

// RetentionLease excludes membership, closure, checkpoint, backup, transfer,
// emergency, promotion, release and pin changes until Release, which the
// loop calls once per pass, after the last unlink or on any refusal. Release
// must return once its ctx ends, which only ReleaseTimeout does: a change of
// the authority waits for it. A lease whose Release failed may still be held;
// its holder must then refuse the next Acquire or prove it gone. A release of
// frames takes two passes under the same checkpoint: a holder that names a new
// one in every pass is never trimmed and uses up the reserve of a full stream.
type RetentionLease interface {
	Evidence() RetentionEvidence
	// VerifyArchive proves that durable, published archives of the
	// checkpoint chain hold stream's frames from through through
	// byte-exactly. It must refuse when the chain begins above from. from is in
	// the lowest instance the trim can unlink, a partly unlinked one included.
	VerifyArchive(ctx context.Context, stream record.OriginStream, from, through uint64) error
	Release(ctx context.Context) error
}

// RetentionEvidence is what the lease holder surveyed under the lease. Lease
// is its fresh UUID. Checkpoint is the digest of the published closure
// checkpoint, Manifest its exact object and Inputs the RC22 verifier's facts
// (the installed authority replaces Inputs.Authority). Pins and Holds are the
// surveyed obligations. Surveyed must list every category somebody really
// surveyed, with or without pins: retention.PinCategories, and Checkpoint,
// Membership and Replica (the removed replicas not yet protected-released).
type RetentionEvidence struct {
	Lease      record.UUID
	Checkpoint record.Hash
	Manifest   []byte
	Inputs     ckpt.Inputs
	Pins       []retention.Pin
	Surveyed   []retention.Category
	Holds      retention.RecoveryHolds

	// start stands for Checkpoint, Manifest and Inputs in a chain with transactions (retention_start.go).
	start *trimStart
}

// RetentionObservation is the loop's state. Passes counts finished passes.
// Trims and Reclaimed count trims that unlinked and the instances they
// removed. Through is the highest released prefix. Blocked, Undischarged and
// Err are of the last pass: Blocked says what kept the journal when nothing
// could be released, and Err is nil when the pass trimmed or had nothing to
// do. Stopped is the failure that ended the loop, if any: the shared source
// could not be reopened after a trim, and it now refuses appends.
// ChangesWaiting counts the changes of the authority (Install, I3,
// AttachReads) that wait for the running pass right now; one that stays means
// that the pass hangs, and with it the change. Cleanup is
// about files that earlier trims left and does not affect Err. Reserve is the
// present room of the stream: Short, TooSmall and NoCheckpoints say that its
// limits do not fit retention, Withheld how many frames new work can never use.
type RetentionObservation struct {
	Passes       uint64
	Trims        int
	Reclaimed    int
	Through      uint64
	Blocked      []retention.Reason
	Undischarged []record.Launch
	Err          error
	Stopped      error
	Cleanup      RetentionCleanup
	Reserve      segment.ReserveState

	ChangesWaiting int
}

type retentionGC struct {
	o         RetentionOptions
	self      record.Launch
	repl      *Replication
	sender    *delivery.Sender
	src       *segment.OriginSource
	cancel    context.CancelFunc
	done      chan struct{}
	closeOnce sync.Once
	mu        sync.Mutex
	obs       RetentionObservation
	peersMu   sync.Mutex // orders the reads of the authority in syncPeers

	// The rest is only used by the goroutine that runs the passes.
	clean     map[record.OriginStream]bool // see cleanup
	unsettled bool                         // a copy did not reopen after a trim

	// Set by the catch-up service (retention_streams.go), whose passes also trim
	// other streams than o.Stream. generation, when not 0, is the only install
	// they may run under.
	generation  uint64
	checkpoints func(replica record.Launch, stream record.OriginStream) []byte
	releases    func(ctx context.Context, release record.NormalRef) ([]byte, error)
	// within is checkpoints for the newest one that ends at or below end, or nil.
	within func(replica record.Launch, stream record.OriginStream, end uint64) []byte
	// found gives within a checkpoint that a pass read from a copy. nil: nobody keeps it.
	found func(replica record.Launch, stream record.OriginStream, c olderCheckpoint)
	// room runs write, which appends a release to o.Stream, if the disk has room for it. nil: always.
	room func(target gcTarget, write func() error) error
	// wrote gets each new release in o.Stream (own_frames.go), or is nil.
	wrote func(ref record.NormalRef, frame []byte)
}

// errTrimAndRetirement refuses both ways to a trim (startRetention, newCatchUp) beside
// ClientOptions.Retirement (task 9d5, 6c5a). A trim takes frames of a slot that A's memory
// role still holds, so A's copy can never prove them and the slot stays for ever (U3).
// Once A gives up claims too, the copy may be A's only place for them. It ends when a trim
// waits for the memory role and the view.
var errTrimAndRetirement = errors.New("normalnode: this node trims its journals and retires finished mutations; a trim does not wait for that yet, so only one of them may be on")

func (n *Node) startRetention(c ReplicationConfig) error {
	o, d := c.Retention, c.Delivery
	if o == nil {
		return nil
	}
	id := n.lifetime.Identity()
	held := -1
	if d != nil {
		held = slices.IndexFunc(d.Held, func(h delivery.Held) bool { return h.Stream == o.Stream })
	}
	switch {
	case c.Client != nil && c.Client.Retirement:
		return errTrimAndRetirement
	case held < 0 || o.Stream.Origin != id.Node:
		return fmt.Errorf("retention needs the delivery loop to hold this node's own stream")
	case c.Promises == nil:
		// Without the floor an authority ends only by an Install, which waits
		// for the pass: a hung pass would keep a replaced authority permitted.
		return fmt.Errorf("retention needs the promise floor (Promises)")
	case o.Stream.Journal != o.Journal || c.Roles != nil && c.Roles.Journal != o.Journal:
		return fmt.Errorf("retention trims only the stream of this node's current origin journal")
	case o.Backend == nil || o.Intents == nil || o.IntentDir == "" || o.Leases == nil || o.Exclusive == nil || o.Interval < 0 || o.ReleaseTimeout < 0:
		return fmt.Errorf("invalid retention configuration")
	}
	if err := d.Held[held].Source.ReserveRelease(context.Background(), nil); err != nil {
		return fmt.Errorf("retention needs a stream with more or larger instances: %w", err)
	}
	g := &retentionGC{o: *o, src: d.Held[held].Source, self: record.Launch{Node: id.Node, Incarnation: id.Incarnation}, repl: n.repl, sender: n.delivery.sender, done: make(chan struct{})}
	g.repl.onInstalled(g.syncPeers)
	g.syncPeers()
	g.obs.Reserve = g.src.Reserve()
	if g.o.Interval == 0 {
		g.o.Interval = defaultRetentionInterval
	}
	if g.o.ReleaseTimeout == 0 {
		g.o.ReleaseTimeout = defaultReleaseTimeout
	}
	ctx, cancel := context.WithCancel(context.Background())
	g.cancel = cancel
	n.retention = g
	n.services = append(n.services, g)
	go g.run(ctx)
	return nil
}

// syncPeers names the other nodes in S of the installed authority as the peers
// of the source, none installed as unknown. It runs at the start and after every
// change of the installed authority.
func (g *retentionGC) syncPeers() {
	g.peersMu.Lock()
	defer g.peersMu.Unlock()
	g.src.ExpectPeers(g.repl.installedPeers())
}

// installedPeers are the peers of this node in the installed authority, nil
// without one.
func (r *Replication) installedPeers() []record.UUID {
	authority, _, _, ok := r.installedAt()
	if !ok {
		return nil
	}
	return peersOf(authority, r.local.Node)
}

// peersOf returns every node in S but self, never nil: a receiver takes streams
// of all of them, replicas or not.
func peersOf(a record.NormalAuthority, self record.UUID) []record.UUID {
	return slices.DeleteFunc(append([]record.UUID{}, a.Admitted...), func(n record.UUID) bool { return n == self })
}

func (g *retentionGC) run(ctx context.Context) {
	defer close(g.done)
	t := time.NewTicker(g.o.Interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if g.record(g.pass(ctx)) {
			return
		}
	}
}

// Close cancels the pass in flight and waits for it, a reopen after a trim
// included. The trim stops between two steps, never inside a write, and
// leaves a stream that opens; the next lifetime finishes it.
func (g *retentionGC) Close() error {
	g.closeOnce.Do(func() {
		g.cancel()
		<-g.done
	})
	return nil
}

// RetentionObservation returns the GC loop's state; false when it is off
// (the default).
func (n *Node) RetentionObservation() (RetentionObservation, bool) {
	if n.retention == nil {
		return RetentionObservation{}, false
	}
	g := n.retention
	g.mu.Lock()
	defer g.mu.Unlock()
	o := g.obs
	o.Reserve = g.src.Reserve()
	o.Blocked, o.Undischarged = slices.Clone(o.Blocked), slices.Clone(o.Undischarged)
	o.ChangesWaiting = g.repl.lease.waiting()
	return o, true
}

var (
	errRetentionNoAuthority = errors.New("normalnode: retention needs an installed authority")
	errRetentionReinstalled = errors.New("normalnode: the authority was installed again during the retention pass")
)

// gcPass is the outcome of one pass. stop ends the loop.
type gcPass struct {
	blocked   []retention.Reason
	trim      retention.TrimResult
	err, stop error
}

func (g *retentionGC) record(p gcPass) (stopped bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.obs.record(p)
	return p.stop != nil
}

func (o *RetentionObservation) record(p gcPass) {
	o.Passes++
	o.Blocked, o.Undischarged, o.Err, o.Stopped = p.blocked, p.trim.Undischarged, p.err, p.stop
	if n := len(p.trim.Reclaimed); n > 0 {
		o.Blocked = nil // it finished an earlier release
		o.Trims++
		o.Reclaimed += n
		o.Through = max(o.Through, p.trim.Through)
	}
}

// pass runs one GC pass on the loop's own stream.
func (g *retentionGC) pass(ctx context.Context) gcPass { return g.passOn(ctx, gcTarget{}) }

// passOn runs one GC pass on target under one lease. It holds the installed authority
// until it has ended, the reopen and the lease's release included; a change of
// the authority, or a promise of this node, cancels it between two steps.
func (g *retentionGC) passOn(ctx context.Context, target gcTarget) (p gcPass) {
	ctx, release, err := g.repl.lease.take(ctx)
	if err != nil {
		return gcPass{err: err}
	}
	defer func() {
		if cause := context.Cause(ctx); p.err != nil && errors.Is(cause, errAuthorityChange) {
			p.err = fmt.Errorf("%w: %w", cause, p.err)
		}
		release()
	}()
	authority, hash, generation, err := g.installed()
	if err != nil {
		return gcPass{err: err}
	}
	lease, err := g.o.Leases.Acquire(ctx, g.o.Stream.Volume)
	if err != nil {
		return gcPass{err: err}
	}
	defer func() { // also under a canceled pass, but never without a bound
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), g.o.ReleaseTimeout)
		defer cancel()
		p.err = errors.Join(p.err, lease.Release(ctx))
	}()
	ev := lease.Evidence()
	t := &gcTrim{g: g, target: target, authority: authority, hash: hash, generation: generation, lease: lease, ev: ev}
	if err := t.verify(); err != nil {
		return gcPass{err: err}
	}
	if target.copies != nil {
		p.err = g.sender.Maintain(ctx, g.o.Stream, func(in delivery.Input, _ *segment.OriginSource) (bool, error) {
			return false, t.runCopy(ctx, in, &p)
		})
		return p
	}
	p.err = g.sender.Maintain(ctx, t.stream(), func(in delivery.Input, src *segment.OriginSource) (bool, error) {
		return t.run(ctx, in, src, &p)
	})
	return p
}

// verify takes the start or the closure checkpoint of the evidence.
func (t *gcTrim) verify() (err error) {
	if t.ev.start != nil {
		return t.begins(t.ev.start)
	}
	in := t.ev.Inputs
	in.Authority = t.authority
	if !slices.Contains(in.Required, t.stream()) {
		in.Required = append(slices.Clone(in.Required), t.stream())
	}
	t.m, err = ckpt.VerifyObject(t.ev.Manifest, t.ev.Checkpoint, in)
	return err
}

// installed is the authority that a pass may run under.
func (g *retentionGC) installed() (record.NormalAuthority, record.Hash, uint64, error) {
	authority, hash, generation, ok := g.repl.installedAt()
	if !ok {
		return authority, hash, 0, errRetentionNoAuthority
	}
	if g.generation != 0 && generation != g.generation {
		return authority, hash, 0, errRetentionReinstalled
	}
	return authority, hash, generation, g.floorOpen(authority)
}

// floorOpen refuses an authority that a promise of this node has closed.
func (g *retentionGC) floorOpen(a record.NormalAuthority) error {
	if err := g.repl.auth.Closed(a); err != nil {
		return fmt.Errorf("%w: %w", errAuthorityFloor, err)
	}
	return nil
}

// gcTrim is one pass's verified evidence.
type gcTrim struct {
	g          *retentionGC
	target     gcTarget
	authority  record.NormalAuthority
	hash       record.Hash
	generation uint64
	lease      RetentionLease
	ev         RetentionEvidence
	m          record.ClosureCheckpoint
	start      *trimStart // nil: m is a published checkpoint
}

// gcTarget is what one pass trims. The zero value is the loop's own stream.
// The release frame is always written to that one.
type gcTarget struct {
	stream record.OriginStream
	copies *receiver.Receiver // set when stream is another node's: its copy
}

func (t *gcTrim) stream() record.OriginStream {
	if t.target.stream == (record.OriginStream{}) {
		return t.g.o.Stream
	}
	return t.target.stream
}

// run calculates and, when something may go, trims src, an own stream. It
// reports whether src was reopened.
func (t *gcTrim) run(ctx context.Context, in delivery.Input, src *segment.OriginSource, p *gcPass) (bool, error) {
	t.cleanup(ctx, src)
	other, err := elsewhere{records: t.g.o.Records}, error(nil)
	if own := t.g.o.Stream; t.stream() != own {
		if other.checkpoints, err = ownCheckpoints(ctx, t.g.self.Node, own, in.Frames, t.g.src); err != nil {
			return false, err
		}
	}
	pins, err := ownEvidencePins(ctx, t.g.self.Node, t.stream(), in.Frames, src, other)
	if err != nil {
		return false, err
	}
	if err := t.goesOn(ctx, in, src); err != nil {
		return false, err
	}
	if t.g.repl != nil {
		pins = append(pins, t.g.repl.order.certificates.pins(t.stream())...)
	}
	last, err := t.certificatePin(ctx, src)
	if err != nil {
		return false, err
	}
	pins = append(pins, last...)
	d, err := t.decide(ctx, in, src, pins, p)
	if err != nil || d.through == 0 {
		return false, err
	}
	var reopened bool
	cfg := t.config(src, t.g.o.Backend, d, in.Replicas)
	cfg.Scan = t.scan(ctx)
	err = t.g.o.Exclusive(ctx, func() error {
		var err error
		t.g.clean = nil
		p.trim, err = retention.Trim(ctx, cfg)
		if !p.trim.Changed {
			return err
		}
		reopened = true
		// Not cut by Close: a canceled reopen would poison a sound source. A
		// failed release frame poisons the loop's own stream, which may be
		// another one than src.
		p.stop = errors.Join(src.Reopen(context.WithoutCancel(ctx)), t.g.ownFailed(src))
		return errors.Join(err, p.stop)
	})
	return reopened, err
}

// ownFailed is the failure of the loop's own stream, unless that is src.
func (g *retentionGC) ownFailed(src *segment.OriginSource) error {
	if g.src == src {
		return nil
	}
	return g.src.Err()
}

// gcDecision is what a trim may do: through is the highest sequence that may
// go, 0 for nothing.
type gcDecision struct {
	grant   retention.StreamGrant
	through uint64
	lag     []delivery.Lag
}

// decide joins the evidence for the stream held in src and has the lease holder
// prove the archive of what may go. It writes nothing.
func (t *gcTrim) decide(ctx context.Context, in delivery.Input, src *segment.OriginSource, pins []retention.Pin, p *gcPass) (gcDecision, error) {
	if err := t.checkReplicas(in.Replicas); err != nil {
		return gcDecision{}, err
	}
	cut, err := t.sourceCut(in)
	if err != nil {
		return gcDecision{}, err
	}
	segments, low := inventoryOf(t.stream(), src)
	input := retention.Input{Delivery: in, Segments: segments, Surveyed: t.ev.Surveyed, Holds: t.ev.Holds, Window: retention.Window{Frames: t.g.o.WindowFrames}}
	covered := cut.Through
	if t.target.copies != nil && len(segments) > 0 {
		// A copy may end below the cut: it lags, or only checkpoints follow,
		// which nobody owes it.
		covered = min(covered, segments[len(segments)-1].Last)
	}
	if through := t.archived(low, covered); through > 0 {
		input.Releases = []retention.Release{{Stream: t.stream(), Through: through}}
	}
	if input.Pins, err = t.pins(); err != nil {
		return gcDecision{}, err
	}
	input.Pins = append(input.Pins, pins...)
	rep := retention.Calculate(input)
	grant, through := retention.GrantFor(rep, t.ev.Surveyed, t.stream(), cut.Through)
	if through == 0 {
		p.blocked = blockers(rep, grant, t.stream())
		through = interrupted(src) // Trim still holds it to every floor
	}
	if through == 0 || slices.ContainsFunc(grant.Floors, func(f record.CategoryFloor) bool { return f.State == record.FloorUnknown }) {
		return gcDecision{}, nil
	}
	from := low
	if src.Remnant() {
		from = low - 1 // the end of the instance that is partly unlinked
	}
	if err := t.proven(ctx, t.stream(), from, through); err != nil {
		return gcDecision{}, err
	}
	return gcDecision{grant: grant, through: through, lag: rep.Lag}, nil
}

// checkReplicas requires a current launch of every other node of R(v): one
// the delivery loop does not know has no lag entry and would hold nothing.
// Every replica counts as INCREMENTAL, also under a BASELINE_REQUIRED policy;
// that only retains more.
func (t *gcTrim) checkReplicas(known []record.Launch) error {
	s := t.stream()
	i := slices.IndexFunc(t.authority.Volumes, func(v record.NormalVolume) bool { return v.Volume == s.Volume })
	if i < 0 {
		return fmt.Errorf("retention: volume not in the installed authority")
	}
	v := t.authority.Volumes[i]
	if s.Cluster != t.authority.Cluster || s.Generation != v.Generation || s.Configuration != v.Configuration || s.Epoch != v.Epoch {
		return fmt.Errorf("retention: stream is not of the installed volume history")
	}
	for _, node := range v.Replicas {
		if node != t.g.self.Node && !slices.ContainsFunc(known, func(l record.Launch) bool { return l.Node == node }) {
			return fmt.Errorf("retention: the delivery loop has no current lifetime of replica %s", node)
		}
	}
	return nil
}

// sourceCut returns the checkpoint's cut of the stream; when its last frame
// is still retained here it must be exactly the one the checkpoint names.
func (t *gcTrim) sourceCut(in delivery.Input) (record.SourceCut, error) {
	i := slices.IndexFunc(t.m.Sources, func(c record.SourceCut) bool { return c.Stream == t.stream() })
	if i < 0 && t.start != nil {
		return record.SourceCut{Stream: t.stream()}, nil // no frame of the start's history is in it, or names one in it: nothing goes yet
	}
	if i < 0 {
		return record.SourceCut{}, fmt.Errorf("retention: the checkpoint does not list the stream")
	}
	cut := t.m.Sources[i]
	for _, f := range in.Frames {
		if f.Ref.Stream == cut.Stream && f.Ref.Sequence == cut.Through && (cut.Last == nil || *cut.Last != f.Ref) {
			return cut, fmt.Errorf("retention: the checkpoint names another frame at %d", cut.Through)
		}
	}
	return cut, nil
}

// inventoryOf lists every whole retained instance and the first retained
// sequence. The files carry no times, so there is no age window.
func inventoryOf(stream record.OriginStream, src *segment.OriginSource) (out []retention.Segment, low uint64) {
	low = 1
	if as := src.Anchors(); len(as) > 0 {
		low = as[len(as)-1].First
	}
	for _, in := range append(src.LowerInstances(), src.Instances()...) {
		out = append(out, retention.Segment{Stream: stream, First: in.First, Last: in.Last, Bytes: in.Bytes, Closed: in.Sealed})
		low = min(low, in.First)
	}
	return out, low
}

// archived is the origin's protected release: the end of the checkpoint's
// contiguous archive of the stream from low, the first frame still here (what
// lies below went under an earlier release). With an unresolved grant or an
// open transaction it is 0: which frames those need is not derived yet. A start has no archive, and
// needs the frame at its cut; a copy that ends below keeps its last frame.
func (t *gcTrim) archived(low, through uint64) uint64 {
	if t.start != nil {
		return max(through, 1) - 1
	}
	if len(t.m.Unresolved) > 0 || len(t.m.Decisions) > 0 {
		return 0
	}
	next := low
	for _, a := range t.m.Archive { // ascending and disjoint per stream
		if a.Stream == t.stream() && a.First <= next && a.Last >= next {
			next = a.Last + 1
		}
	}
	return min(next-1, through)
}

// pins joins the surveyed pins and the checkpoint's own.
func (t *gcTrim) pins() ([]retention.Pin, error) {
	out := slices.Clone(t.ev.Pins)
	for _, p := range t.m.Pins {
		c, err := retention.CategoryFromWire(p.Category)
		if err != nil {
			return nil, err
		}
		out = append(out, retention.Pin{Category: c, Stream: p.Stream, From: p.From, ID: "checkpoint"})
	}
	return out, nil
}

// interrupted is the prefix an anchored release already named when an
// interrupted trim left part of its last instance, which no inventory lists.
func interrupted(src *segment.OriginSource) uint64 {
	if as := src.Anchors(); len(as) > 0 && src.Remnant() && as[len(as)-1].Basis == segment.AnchorRelease {
		return as[len(as)-1].First - 1
	}
	return 0
}

// blockers are the report's reasons for the stream plus the floors that are
// UNKNOWN because nobody surveyed the category.
func blockers(rep retention.Report, grant retention.StreamGrant, stream record.OriginStream) []retention.Reason {
	var out []retention.Reason
	explained := map[uint16]bool{}
	for _, r := range rep.Reasons {
		if r.Stream != stream && r.Stream != (record.OriginStream{}) {
			continue
		}
		out = append(out, r)
		if tag, err := r.Category.WireTag(); err == nil && r.Unknown {
			explained[tag] = true
		}
	}
	for _, f := range grant.Floors {
		if f.State != record.FloorUnknown || explained[f.Category] {
			continue
		}
		c, _ := retention.CategoryFromWire(f.Category) // GrantFor wrote it
		out = append(out, retention.Reason{Category: c, Stream: stream, Unknown: true, Detail: "category unknown or not surveyed"})
	}
	return out
}

// scan reads the loop's own stream before the pass takes its lock: every write of this node waits for that lock, and with 50 MB in the
// journal the read took 4.5 s on a loaded machine. If it fails, the trim reads the stream itself and says what is wrong.
func (t *gcTrim) scan(ctx context.Context) *retention.ReleaseScan {
	s, err := retention.ScanReleases(ctx, t.g.src, t.stream())
	if err != nil {
		return nil
	}
	return s
}

func (t *gcTrim) config(src *segment.OriginSource, backend segment.Backend, d gcDecision, replicas []record.Launch) retention.TrimConfig {
	o := t.g.o
	var room func(func() error) error
	if t.g.room != nil {
		room = func(write func() error) error { return t.g.room(t.target, write) }
	}
	return retention.TrimConfig{WriteRelease: room, Wrote: t.g.wrote, Self: t.g.self, Own: t.g.src, OwnStream: o.Stream, Target: src, TargetStream: t.stream(), Backend: backend,
		Intents: o.Intents, IntentDir: o.IntentDir, Through: d.through, OtherRelease: t.g.releases,
		Leases: passLease{retention.Grant{Lease: t.ev.Lease, Authority: t.hash, Checkpoint: t.ev.Checkpoint, Streams: []retention.StreamGrant{d.grant}}},
		Discharge: retention.DischargeFunc(func(_ context.Context, release record.NormalRef) ([]record.Launch, error) {
			// The last check before anything is unlinked. lag predates this
			// pass's release frame, so only a reused one is ever discharged.
			if !t.g.repl.stillInstalled(t.generation) {
				return nil, errRetentionReinstalled
			}
			if err := t.g.floorOpen(t.authority); err != nil {
				return nil, err
			}
			return retention.Undischarged(d.lag, replicas, release), nil
		})}
}

// passLease hands Trim the grant of the lease the pass already holds; the
// pass releases that lease itself, after the source is reopened.
type passLease struct{ grant retention.Grant }

func (l passLease) Acquire(context.Context, record.UUID) (retention.Lease, error) { return l, nil }
func (l passLease) Grant() retention.Grant                                        { return l.grant }
func (l passLease) Release() error                                                { return nil }
