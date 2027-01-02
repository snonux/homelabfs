package normalnode

// Catch-up between replicas in a running daemon (task gb5;
// docs/spec/Checkpoints-W3-daemon-wiring.md). StartCatchUp runs one goroutine
// that keeps one round per install of an authority. A round is
//
//   - the receiver of the volume: it takes the other nodes' frames into copies
//     and writes its checkpoints into this node's own stream;
//   - the delivery loop over this node's own streams, the current one and those
//     of its earlier lifetimes.
//
// Every install ends the round before the next one is built, so no two
// receivers ever have a copy open. All own streams come from the roles'
// SharedJournals: the checkpoints are appended under the same lock as the
// roles' frames.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/delivery"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/transport"
)

// defaultCatchUpPass bounds a delivery pass, and with it how long a peer that
// takes nothing holds up the others.
const defaultCatchUpPass = 10 * time.Second

// CatchUpOptions configures StartCatchUp. Dial opens a bulk connection to a
// node. Interval spaces the checkpoints, their PROGRESS and the delivery
// passes (zero: one second). Report gets the failures of a few fixed operations,
// each with the peer it is about (zero: none), and nil once such an operation
// succeeds; it must not block.
// Retention, nil by default, also trims the streams. Space, nil by default, lets the admin
// socket say whether the disk of the journals has room for an archive. The
// opt-in replica resync driver also requires Space on the receiving node.
type CatchUpOptions struct {
	Dial      BulkDialer
	Interval  time.Duration
	Report    func(op string, peer record.UUID, err error)
	Retention *CatchUpRetention
	// BelowStarts, if not zero, is the pause between two passes of the trim below the agreed starts of a volume with
	// transactions (retention_start.go). It needs those, and excludes Retention.
	BelowStarts time.Duration
	// Snapshots is this node's book of the snapshot sets, nil without one. BelowStarts lets a record of a set go that the book has.
	Snapshots SnapshotRecords
	Space     SpaceSource
	// Returns: the node that is neither A nor B can come back with its data (9d5, Takeover part
	// 20). It sends its stream to A and keeps no copy, and there is no mesh: A must be the only
	// one that knows it, and nothing that others confirmed may lie on its disk. Every node of
	// the cluster sets it, or none.
	Returns bool
	// After, if not nil, is closed when the service may open this node's journal: after the
	// pass that brings the node back.
	After <-chan struct{}
	// pass bounds a delivery pass; zero is defaultCatchUpPass. Only tests set it.
	pass time.Duration
	// storeWait is the pause between two reads of a closure store that cannot be read; zero is
	// defaultStoreWait. Only tests set it.
	storeWait time.Duration
}

// CatchUp is the running service. The node closes it.
type CatchUp struct {
	o         CatchUpOptions
	self      record.Launch
	repl      *Replication
	roles     RoleConfig
	takeover  *takeoverStart // of the node, nil without ReplicationConfig.Takeover (replica_base.go)
	follows   bool           // this node can be in a whole takeover, so a journal of its own has to have a frame (FollowSuccessor)
	journals  *SharedJournals
	transport *catchUpTransport
	holders   []receiver.StageSource // tests set in-process holders; production uses the transport
	viewer    replicaViewer          // tests set it in place of replicaView (catchup_inspect.go)
	cancel    context.CancelFunc
	done      chan struct{}
	closeOnce sync.Once
	closeErr  error
	late      time.Duration              // when a release that still runs is reported (release)
	gone      goneLooks                  // of fillGone, on the service's goroutine
	resync    resyncMemory               // of the replica resync, from one step to the next
	follow    resyncFollow               // of RoleConfig.Resync (resync_follow.go)
	asking    sync.Mutex                 // held by RequestResync
	views     viewRuns                   // rebuilds of the view at one slot (replica_view.go)
	starts    atomic.Pointer[startRound] // that of round, for the carrier (run_starts.go)

	delivers atomic.Pointer[asyncDelivery] // that of round, for the origin (second_disk.go)
	urged    chan struct{}                 // has room for one: confirm runs before the next step

	lateCopies lateCopies // behind the stop of a takeover (takeover_late_copies.go)

	// mu guards round, lost, wasUnknown, begun and beginning. An ingest holds it shared, so the end of a round waits
	// for the frame in flight. Only the service's goroutine sets round.
	mu    sync.RWMutex
	round *catchUpRound
	lost  map[record.OriginStream]receiver.LostCopy // see noteLost
	// wasUnknown: a round of this lifetime had an own stream that did not open (noteLost).
	wasUnknown bool
	// begun counts the rounds that were begun, also one that failed, and beginning is true while one is
	// (takeover_unopened.go).
	begun     uint64
	beginning bool

	// trimming is held by the passes over all streams and by the end of a
	// round, which so waits for them.
	trimming sync.Mutex
	trimMu   sync.Mutex // guards the five below
	trims    map[record.OriginStream]*RetentionObservation
	stopped  error // the failure of an own stream that ended the trims
	// What the releases of this node hold (trim_hold.go): those that wait by their stream,
	// whether trims are on, and whether a round has looked at every stream of this lifetime
	// without a pass that ended as blocked.
	releases    map[record.OriginStream]releaseState
	trimsOn     bool
	lookedAtAll bool

	room atomic.Pointer[admin.ArchiveRoom] // the last answer of o.Space, or nil

	peersMu  sync.Mutex     // guards reserved; orders the reads of the authority in syncPeers
	reserved *SharedJournal // the latest own stream with a reserve, or nil
}

// catchUpRound is what one install runs.
type catchUpRound struct {
	generation uint64
	volume     record.NormalVolume
	own        *SharedJournal
	earlier    []*SharedJournal
	// unknown is why not every earlier stream of this node is known; nil when
	// all are.
	unknown error
	// cuts are the cut ends that explain all of unknown, at a node that takes them for frames that were never written; nil if anything
	// else is behind it (doubt).
	cuts    []ownCut
	damaged error // one of them neither opens nor ends in one cut write: a doubt about the whole disk (Q1)
	// torn are the earlier journals with a cut end. Their whole frames are sent and their
	// checkpoints read. For everything else they are among the unknown ones.
	torn     []delivery.Held
	receiver *receiver.Receiver // nil on a node outside R(v)
	// late is whether stream is that of a sequencer over which a takeover stopped this node (takeover_late_copies.go). Nil on a
	// node outside R(v).
	late func(stream record.OriginStream) bool
	hash record.Hash // of the authority, beside late
	// returning: node A told a returning node its floor, and the return is not complete.
	returning func() bool
	delivery  *asyncDelivery
	trims     *retentionGC                      // nil without a lease holder, or when refused
	refused   error                             // why this round has no trims
	replicas  []record.Launch                   // as delivery has them
	resync    *resyncRun                        // the latest one, or nil (resync_run.go)
	starts    *startRound                       // run_starts.go
	passed    map[record.OriginStream]*passedOn // run_gone.go
	// stays are own journals of an earlier authority with records that nobody else has (retention_ended.go).
	stays map[record.OriginStream]bool
	// ended: all others of those are gone. No new ones come while this round lasts.
	ended bool
}

// StartCatchUp starts the service on a node whose roles write to
// SharedJournals. It must run before the node's first session, and on every
// node of the cluster or on none: it makes this node open sessions with nodes
// that it does not depend on. An ordered restart reserves the copies
// for inspection instead, for the entire lifetime, so with Returns the service then only sends.
func (n *Node) StartCatchUp(o CatchUpOptions) (*CatchUp, error) {
	if n.repl == nil || n.carrier == nil {
		return nil, fmt.Errorf("normalnode: catch-up needs role state and a session carrier")
	}
	if (o.Retention != nil || o.BelowStarts != 0) && n.promises == nil {
		return nil, fmt.Errorf("normalnode: retention needs the promise floor") // see startRetention
	}
	if o.Returns && o.After != nil {
		if err := n.reserveCopies(copyInspection); err != nil { // as RunRestart does later
			return nil, err
		}
	} else if err := n.reserveCopies(copyDelivery); err != nil {
		return nil, err
	}
	c, err := newCatchUp(n.repl, n.carrier, o)
	if err != nil {
		return nil, err
	}
	c.journals.cuts.Store(n.takesCuts())
	c.follows, c.takeover = n.takesCuts(), n.takeover
	ctx, cancel := context.WithCancel(context.Background())
	c.cancel = cancel
	go c.run(ctx)
	if err := n.Attach(c); err != nil {
		return nil, errors.Join(err, c.Close())
	}
	n.catchUp.Store(c)
	return c, nil
}

// newCatchUp builds the service without its goroutine.
func newCatchUp(repl *Replication, carrier *SessionCarrier, o CatchUpOptions) (*CatchUp, error) {
	if repl.roles == nil || o.Dial == nil || o.Report == nil || o.Interval < 0 {
		return nil, fmt.Errorf("normalnode: catch-up needs role state, a dialler and a report")
	}
	shared, ok := repl.roles.cfg.Journals.(interface{ Shared() *SharedJournals })
	if !ok {
		return nil, fmt.Errorf("normalnode: catch-up needs shared journals")
	}
	journals := shared.Shared()
	if err := o.belowStarts(repl.roles.cfg.runs); err != nil {
		return nil, err
	}
	if o.Retention != nil && repl.roles.cfg.holds != nil && !repl.roles.cfg.runs.trimsBelowStarts(o.Retention) {
		return nil, errTrimAndRetirement
	}
	if t := o.Retention; t != nil && (t.Leases == nil || t.Interval < 0 || t.ReleaseTimeout < 0) {
		return nil, fmt.Errorf("normalnode: invalid retention configuration")
	} else if t != nil && t.ReleaseTimeout == 0 {
		t := *t
		t.ReleaseTimeout = defaultReleaseTimeout
		o.Retention = &t
	}
	if o.Interval == 0 {
		o.Interval = defaultDeliveryInterval
	}
	c := &CatchUp{o: o, late: clientPassLimit, self: repl.local, repl: repl, roles: repl.roles.cfg, journals: journals, done: make(chan struct{}), urged: make(chan struct{}, 1), trims: map[record.OriginStream]*RetentionObservation{}, releases: map[record.OriginStream]releaseState{}}
	c.transport = newCatchUpTransport(carrier, o.Dial, c.ingestSent, o.Report)
	c.transport.passes = c.passes
	c.transport.catchUp, c.transport.own = c, &journals.frames
	tell := tellOwn(c.transport.tellBefore)
	carrier.tells.Store(&tell)
	heard := takeStart(c.heardStart)
	carrier.starts.Store(&heard)
	repl.roles.catchUp.Store(c)
	if !o.Returns {
		repl.joinMesh()
	}
	if o.Retention != nil {
		repl.onInstalled(c.syncPeers)
	}
	return c, nil
}

// Close ends the round and every bulk connection. What is owed stays in the
// journals and checkpoints.
func (c *CatchUp) Close() error {
	c.closeOnce.Do(func() {
		c.cancel()
		<-c.done
		c.closeErr = c.end()
		c.transport.close()
	})
	return c.closeErr
}

// Serve takes an accepted bulk connection.
func (c *CatchUp) Serve(conn *transport.Conn) { c.transport.serve(conn) }

func (c *CatchUp) run(ctx context.Context) {
	defer close(c.done)
	if c.o.Retention != nil {
		var trims sync.WaitGroup
		trims.Go(func() { c.runTrims(ctx) })
		defer trims.Wait()
	}
	if c.o.After != nil {
		select {
		case <-ctx.Done():
			return
		case <-c.o.After:
		}
	}
	t := time.NewTicker(c.o.Interval)
	defer t.Stop()
	for {
		c.step(ctx)
		c.askRoom(ctx)
		for ticked := false; !ticked; {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				ticked = true
			case <-c.urged:
				c.confirm(ctx)
			}
		}
	}
}

// askRoom asks the disk of the journals for its space, for the admin socket.
func (c *CatchUp) askRoom(ctx context.Context) {
	if c.o.Space != nil {
		room := adminArchiveRoom(ctx, c.o.Space, c.repl.largestCheckpoint(), time.Now())
		room.Floor = c.roles.room.floor()
		c.room.Store(room)
	}
}

// releaseRoles lets the memory roles of this node go through what its copies have by now: A's
// (client_release.go), and B's ordinary role on a node that is B with runs
// (run_partner_release.go).
func (c *CatchUp) releaseRoles() {
	if cl := c.repl.releasing(); cl != nil {
		c.release(cl)
	}
	if mine, err := c.repl.releaseOwn(); mine {
		c.o.Report("memory role of B", record.UUID{}, err)
	}
}

// lookPin notes B's pin of its copy of A's stream on a node that is B with runs
// (run_partner_pin.go), and reports a full pin and a disk that cannot say what it covers.
func (c *CatchUp) lookPin(ctx context.Context, rcv *receiver.Receiver) {
	if rcv == nil {
		return
	}
	for _, s := range rcv.Copies() {
		if !c.repl.pinsCopy(s) {
			continue
		}
		ev, err := rcv.CopyEvidence(s)
		if err == nil {
			err = c.repl.notePin(ctx, s, ev.Source)
		}
		c.o.Report("pin of B's copy of A's stream", record.UUID{}, err)
	}
}

// step brings the round in line with the installed authority, writes the due
// checkpoints and sends them, and lets A's memory role go through what the copies
// have by now.
func (c *CatchUp) step(ctx context.Context) {
	a, hash, generation, ok := c.repl.installedAt()
	if r := c.current(); r != nil && (!ok || r.generation != generation) {
		if err := c.end(); err != nil {
			c.o.Report("end of a catch-up round", record.UUID{}, err)
		}
	}
	// Outside S, or once a promise closed the authority, this node appends
	// nothing, and installs nothing.
	if !ok || c.repl.auth.Permitted(c.self) == 0 {
		c.current().stopRuns()
		return
	}
	if c.current() == nil {
		err := c.begin(ctx, a, generation)
		c.o.Report("catch-up", record.UUID{}, err)
		if err != nil {
			return
		}
	}
	r := c.current()
	c.lookPin(ctx, r.receiver) // before the release, which a full pin refuses
	if cfg := c.roles.runs; cfg != nil && cfg.capacity.permits(hash) {
		c.driveResync(ctx, r, a)
	} else if c.roles.Resync {
		c.followResync(ctx, r, a, hash)
	}
	if cfg := c.roles.runs; cfg != nil && cfg.starts != nil && r.receiver != nil {
		c.driveStarts(ctx, r, a, hash)
	}
	c.releaseRoles()
	if now := c.receivers(a, r.volume); !slices.Equal(now, r.replicas) {
		r.replicas = now
		r.delivery.sender.SetReplicas(now)
		c.transport.keepPeers(now)
	}
	if r.receiver == nil {
		return
	}
	c.fillGone(ctx, a, generation)
	c.passGone(ctx, r, a)
	c.transport.kept.drop(r.volume.Epoch, func(s record.OriginStream) uint64 { return r.receiver.Status(s).Through })
	c.journals.frames.drop(r.own.Stream(), c.transport.confirmed(r.replicas, r.own.Stream()))
	err := r.flush(ctx)
	checkpoints, cerr := r.receiver.Checkpoints()
	c.o.Report("receiver checkpoints", record.UUID{}, errors.Join(err, cerr))
	if cerr != nil {
		return
	}
	c.transport.roomAgain(func(s record.OriginStream) bool { return c.roomAgain(ctx, r, s) })
	if r.trims != nil {
		c.transport.table.reached(func(s record.OriginStream) uint64 { return r.receiver.Status(s).Through })
	}
	c.transport.push(ctx, checkpoints)
}

func (c *CatchUp) current() *catchUpRound {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.round
}

// begin builds the round of one install.
func (c *CatchUp) begin(ctx context.Context, a record.NormalAuthority, generation uint64) error {
	if len(a.Volumes) != 1 {
		return fmt.Errorf("normalnode: catch-up of %d volumes, not one", len(a.Volumes))
	}
	defer c.begins()()
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		return err
	}
	r := &catchUpRound{generation: generation, volume: a.Volumes[0], starts: &startRound{hash: hash, partner: a.OwnerPartner.Node, answers: a.NamesObjects()}}
	if r.own, err = c.journals.Journal(ctx, originStream(a, c.self.Node, c.roles.Journal)); err != nil {
		return err
	}
	if err = c.openEarlier(ctx, a, r); err != nil {
		return err
	}
	receives := slices.Contains(r.volume.Replicas, c.self.Node)
	if c.o.Returns && !keepsCopies(a, c.self.Node) {
		receives = false
	} else if c.o.After != nil {
		return fmt.Errorf("normalnode: node A or B comes back, and only node C can")
	}
	if receives {
		if err = c.openReceiver(ctx, a, r); err != nil {
			return err
		}
	}
	c.forgetOthers(a)
	r.replicas = c.receivers(a, r.volume)
	patience := time.Duration(0)
	if !c.o.Returns && keepsNoCopy(a, r.volume.Volume, c.self.Node) {
		patience = spareDialPatience
	}
	r.delivery, err = newAsyncDelivery(c.self, DeliveryOptions{DialPatience: patience, Volume: r.volume.Volume, Replicas: r.replicas, Held: r.held(), Dial: c.transport.dial,
		Credits: c.roles.Budget, Interval: c.o.Interval, PassTimeout: max(cmp.Or(c.o.pass, defaultCatchUpPass), c.o.Interval)})
	if err != nil {
		return err
	}
	if c.o.Retention != nil {
		if err := c.startTrims(ctx, a, r); err != nil {
			r.refused = err // the round runs without it
			c.o.Report("retention", record.UUID{}, err)
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.round = r
	c.delivers.Store(r.delivery)
	c.setStarts(r.starts)
	return nil
}

// doubt is why this node may not know all that it confirmed: unknown, but nil if only cut ends are behind that. Then its copies count.
// A trim still wants every journal, and asks for unknown.
func (r *catchUpRound) doubt() error {
	if r.cuts != nil {
		return nil
	}
	return r.unknown
}

// openEarlier opens the journals of the launches before this one, as far as that goes.
func (c *CatchUp) openEarlier(ctx context.Context, a record.NormalAuthority, r *catchUpRound) (err error) {
	if r.earlier, r.unknown = c.journals.Earlier(ctx, a, c.self.Node, c.roles.Journal); r.unknown == nil {
		return nil
	}
	c.o.Report("earlier journals", record.UUID{}, r.unknown)
	cuts, left := c.journals.cutEnds(ctx, a, c.self.Node, c.roles.Journal, r.unknown)
	if left == nil {
		r.cuts = cuts
		r.torn = heldOf(r.cuts)
		return nil
	}
	if r.torn, err = c.journals.Torn(ctx, a, c.self.Node, c.roles.Journal); err != nil {
		return err
	}
	r.damaged = c.journals.Damaged(ctx, a, c.self.Node, c.roles.Journal)
	return nil
}

// openReceiver opens this node's copies and reports each one that lost frames
// this node confirmed: their creator may have let them go since. It is an alarm
// only. The copy goes on from what it has, and gets the frames again when the
// creator still has them. Until then nobody reads from it (adminCopies).
func (c *CatchUp) openReceiver(ctx context.Context, a record.NormalAuthority, r *catchUpRound) error {
	r.returning = func() bool { return c.repl.excluded.Load() != nil }
	var err error
	if r.hash, err = record.NormalAuthorityHash(a); err != nil {
		return err
	}
	r.late = func(s record.OriginStream) bool { return c.isLate(a, r.hash, s) }
	cuts, unread := c.cutsAtOpen(ctx, a)
	if err := ctx.Err(); err != nil { // a stop is no doubt about the disk
		return err
	}
	var earlier []*segment.OriginSource
	for _, j := range r.earlier {
		earlier = append(earlier, j.OriginSource)
	}
	for _, h := range r.torn { // what it confirmed there counts, though it may not be all
		earlier = append(earlier, h.Source)
	}
	covered := func(ctx context.Context, s record.OriginStream) (*record.NormalRef, error) {
		return coveredBy(ctx, c.journals.backend, a, s)
	}
	rcv, err := receiver.Open(ctx, receiver.Config{Backend: c.journals.backend, Self: c.self, Authority: a, Volume: r.volume.Volume,
		Own: r.own.OriginSource, OwnStream: r.own.Stream(), OwnLimits: c.journals.limits, CopyLimits: c.journals.limits, Earlier: earlier, EarlierUnknown: r.doubt() != nil, Interval: c.o.Interval,
		Covered:        covered,
		Readback:       &c.journals.installed,
		CheckpointLoan: true, // else a node that writes little stops confirming (task sc5)
		// step asked whether this launch may append at all; a promise can close a since.
		Permitted: func() bool { return c.repl.auth.Closed(a) == nil },
		Wrote:     c.journals.frames.wrote, // own_frames.go
		// Another authority can come without a promise. The last checkpoints of the round are
		// still written then, but no copy is changed for the authority that ended.
		MayInstall: func() bool { return c.repl.stillInstalled(r.generation) },
		// A copy or a checkpoint can wait, a granted write cannot (write_floor.go).
		OwnRoom: func(awaited bool) bool {
			return c.roles.room.with(c.hold()).sparesCheckpoint(context.Background(), awaited)
		},
		Room: func(size int, frame receiver.CopyFrame) bool {
			return c.roles.room.with(c.hold()).sparesCopy(context.Background(), size, frame)
		},
		Opens:  c.follows && onlyCopiesUnder(a, c.self.Node) && !c.repl.leavesJournal(a, r.hash),
		Mends:  c.roles.Resync,
		Pinned: c.repl.pinFull}) // refuses nothing without runs (run_partner_pin.go)
	if err != nil {
		return err
	}
	c.reportCuts(rcv)
	c.noteLost(ctx, a, r, rcv, cuts, errors.Join(unread, r.damaged))
	var lost error // all in one report: the log shows only a few of an operation
	for _, l := range rcv.Lost() {
		held := ""
		if l.Cut {
			held = fmt.Sprintf(". The write of frame %d was cut off; what is there stays until its creator has sent that frame again", l.Through+1)
		}
		lost = errors.Join(lost, fmt.Errorf("normalnode: the copy of node %s's journal %s ends at %d, but this node confirmed %d%s. The status names it until that ends: %s", l.Stream.Origin, l.Stream.Journal, l.Through, l.Confirmed, held, lossNeeds(l.Through, l.Confirmed)))
	}
	if lost != nil {
		c.o.Report("copy lost frames", record.UUID{}, lost)
	}
	r.receiver = rcv
	return nil
}

// reportCuts reports the ends of cut writes that the open of the copies set aside, and
// what earlier opens had: a kill between a move and its report would hide that one.
func (c *CatchUp) reportCuts(rcv *receiver.Receiver) {
	var cut, kept error
	for _, a := range rcv.SetAside() {
		what := fmt.Sprintf("within frame %d, %d bytes of it: a write was cut off. That frame is in no receiver checkpoint of this node, and its creator sends it again", a.Sequence, a.Length)
		if a.Seal {
			what = fmt.Sprintf("within the seal behind frame %d, %d bytes of it: a write was cut off. Every frame is there, and the next one writes the seal again", a.Sequence-1, a.Length)
		}
		cut = errors.Join(cut, fmt.Errorf("normalnode: the copy of node %s's journal %s ended %s. The bytes are kept as %s, and the copy goes on after frame %d",
			a.Stream.Origin, a.Stream.Journal, what, a.Path, a.Sequence-1))
	}
	for _, k := range rcv.KeptAside() {
		if k.Err != nil {
			kept = errors.Join(kept, fmt.Errorf("normalnode: whether ends of cut writes to the copy of node %s's journal %s are kept in %s is unknown; the copy itself is open: %w", k.Stream.Origin, k.Stream.Journal, k.Directory, k.Err))
			continue
		}
		kept = errors.Join(kept, fmt.Errorf("normalnode: %d ends of cut writes to the copy of node %s's journal %s, set aside by earlier starts, are kept in %s", k.Files, k.Stream.Origin, k.Stream.Journal, k.Directory))
	}
	if cut != nil {
		c.o.Report("copy cut short", record.UUID{}, cut)
	}
	if kept != nil {
		c.o.Report("cut writes kept", record.UUID{}, kept)
	}
}

// end stops the round; afterwards nobody uses its receiver. The resync and the work for a start end first and
// without a lock: they may wait for the receiver, which a trim or a frame has.
func (c *CatchUp) end() error {
	c.current().stopRuns()
	c.trimming.Lock()
	defer c.trimming.Unlock()
	c.mu.Lock()
	r := c.round
	c.round = nil
	c.setStarts(nil)
	c.mu.Unlock()
	c.views.stop() // it reads the copies; a later one finds no round
	if r == nil {
		return nil
	}
	err := r.delivery.Close()
	c.transport.keepPeers(nil) // also one that a fetch opened and delivery never took
	return err
}

// forgetOthers drops the PROGRESS of lifetimes that a's nodes no longer run. A
// node whose lifetime is not known yet keeps what it reported.
func (c *CatchUp) forgetOthers(a record.NormalAuthority) {
	known := map[record.UUID]record.Launch{}
	for _, node := range a.Admitted {
		if l, ok := c.repl.auth.Expected(node); ok {
			known[node] = l
		}
	}
	c.transport.table.keep(func(l record.Launch) bool {
		now, ok := known[l.Node]
		return slices.Contains(a.Admitted, l.Node) && (!ok || now == l)
	})
}

// keepsCopies reports whether node takes copies with CatchUpOptions.Returns.
func keepsCopies(a record.NormalAuthority, node record.UUID) bool {
	return node == a.Sequencer.Node || node == a.OwnerPartner.Node
}

// replicas are the known lifetimes of the volume's other replicas. One that is
// not known yet is not guessed: delivery to it waits for its first session.
func (c *CatchUp) replicas(v record.NormalVolume) []record.Launch {
	var out []record.Launch
	for _, node := range v.Replicas {
		if l, ok := c.repl.auth.Expected(node); ok && node != c.self.Node {
			out = append(out, l)
		}
	}
	return out
}

// receivers are those of them that take this node's frames.
func (c *CatchUp) receivers(a record.NormalAuthority, v record.NormalVolume) []record.Launch {
	return slices.DeleteFunc(c.replicas(v), func(l record.Launch) bool { return c.o.Returns && !keepsCopies(a, l.Node) })
}

func (r *catchUpRound) held() []delivery.Held {
	out := []delivery.Held{{Stream: r.own.Stream(), Source: r.own.OriginSource}}
	for _, j := range r.earlier {
		out = append(out, delivery.Held{Stream: j.Stream(), Source: j.OriginSource})
	}
	return append(out, r.torn...)
}

// flush writes the due checkpoints while no role appends. Roles get their turn
// between two of its turns. A turn is not cut by ctx: an append that ends in the
// middle closes the stream until a restart. A promise that closes the authority ends
// it, which is no fault: the next step appends nothing at all.
func (r *catchUpRound) flush(ctx context.Context) error {
	err := r.receiver.FlushIn(context.WithoutCancel(ctx), func(turn func() error) error {
		return r.own.Exclusive(ctx, func() error {
			if err := r.own.Err(); err != nil {
				return err
			}
			if r.returning() {
				return receiver.ErrNotPermitted // A's seal stays the last frame until it is installed
			}
			return turn()
		})
	})
	if errors.Is(err, receiver.ErrNotPermitted) {
		return nil
	}
	return err
}

// inventory lists every stream of the volume beside this node's current own one,
// with this node's durable copy of it: the copies of the other nodes' streams
// and the own streams of earlier lifetimes. It refuses rather than leave one
// out. The caller holds the authority lease, so the install stays; no trim may
// run.
func (c *CatchUp) inventory() ([]CheckpointStream, error) {
	_, _, generation, ok := c.repl.installedAt()
	r := c.current()
	switch {
	case !ok || r == nil || r.generation != generation:
		return nil, fmt.Errorf("%w: no catch-up round runs under this install", ErrNotReady)
	case r.unknown != nil:
		return nil, fmt.Errorf("normalnode: not every earlier own stream is known: %w", r.unknown)
	case r.receiver == nil:
		return nil, errors.New("normalnode: this node keeps no copies of the volume")
	}
	var out []CheckpointStream
	for _, j := range r.earlier {
		out = append(out, CheckpointStream{Stream: j.Stream(), Source: j})
	}
	for _, s := range r.receiver.Copies() {
		src, err := r.receiver.Copy(s)
		if err != nil {
			return nil, fmt.Errorf("normalnode: copy of origin %s: %w", s.Origin, err)
		}
		out = append(out, CheckpointStream{Stream: s, Source: src})
	}
	return out, nil
}

// ingest is for the frames that S2 of a takeover or a person brings: D1 and D5 counted them. Those of a session go through ingestSent.
func (c *CatchUp) ingest(ctx context.Context, from record.UUID, frame []byte) (receiver.Reply, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.round == nil || c.round.receiver == nil {
		return receiver.Reply{}, fmt.Errorf("%w: no receiver runs", ErrNotReady)
	}
	return c.round.receiver.Ingest(ctx, from, frame)
}

// ingestSent is ingest for what comes on a bulk connection.
func (c *CatchUp) ingestSent(ctx context.Context, from record.UUID, frame []byte) (receiver.Reply, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.round == nil || c.round.receiver == nil {
		return receiver.Reply{}, fmt.Errorf("%w: no receiver runs", ErrNotReady)
	}
	reply, err := c.ingestLate(ctx, c.round, from, frame)
	if err == nil {
		c.tookChoice(c.round, frame, reply)
	}
	return reply, err
}

// DeliveryObservation returns the last finished delivery pass of the current
// install; false before there is one.
func (c *CatchUp) DeliveryObservation() (DeliveryObservation, bool) {
	r := c.current()
	if r == nil {
		return DeliveryObservation{}, false
	}
	return r.delivery.observe(), true
}

// roomAgain reports whether the copy of s, which took no frame for want of room, has room now, so
// that its creator is asked to send again what it refused.
//
// A stream whose first frames were refused has no copy, and so no checkpoint to ask with (task
// ll5). Need opens the empty copy and makes the checkpoint that says "nothing yet" due; the next
// flush writes it, and the transport sends it twice, as for any other copy. That happens once
// for a stream: from then on it has a copy.
func (c *CatchUp) roomAgain(ctx context.Context, r *catchUpRound, s record.OriginStream) bool {
	if p := c.repl.PartnerPin(); p != nil && p.Stream == s && p.Full {
		return false // B's pin of this copy is full (run_partner_pin.go): asking again brings the same refusal
	}
	if r.late != nil && r.late(s) && c.lateCopies.isFull(r.hash) {
		return false // so too
	}
	st := r.receiver.Status(s)
	if st.TrimWaits != receiver.Ordinary {
		return c.roles.room.with(c.hold()).sparesCopy(ctx, 0, st.TrimWaits)
	}
	if st.State == receiver.StateCapped || !c.roles.room.sparesAgain(ctx) {
		return false
	}
	if st.State != 0 {
		return true
	}
	_, err := r.receiver.Need(ctx, s)
	c.o.Report("a copy that found no room", s.Origin, err)
	return err == nil
}
