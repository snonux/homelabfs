package normalnode

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/nextview"
	"git.buetow.org/homelabfs/internal/replication/memory"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/replication/verify"
	"git.buetow.org/homelabfs/internal/storage"
)

// closure is A's role state for one installed authority. Every Machine and
// memory-recipient call runs inside serial.Sequence: both write A's stream. The one
// exception is the release of a finished slot, which writes nothing.
type closure struct {
	hash           record.Hash
	spent          bool         // its Machine gave out a slot, as far as release knows (errSpent)
	gaveRun        func() bool  // Machine.GaveRun, or it has to finish one (Machine.Unfinished)
	restart        *restartWait // why the released closure is held for good, or nil (roleState.reset)
	passes         bool         // the authority of the released closure has a successor here, so it waits for its last reader only (stillRead)
	left           error        // why its Machine was not abandoned, or nil
	view           *logicalview.Store
	planner        *fsservice.LogicalPlanner
	permissions    fsservice.UnixPermissions
	permissionView fsapi.UUID
	frames         *sequencer.FrameStore
	source         *fencedSource // A's journal, fenced on release
	budget         *admission.Budget
	answers        *admission.Lease // the memory of published (client_ledger.go), or nil
	verifier       *verify.Verifier
	serial         *SerialStream
	firstReceipt   *record.NormalRef // first seal after successful readback, under serial.Sequence
	issued         *sequencer.Issued // where the right of A counts the grants, or nil (takeGate)
	published      *PublishedLog
	machine        *sequencer.Machine
	recipient      *memory.Recipient
	copies         *ownCopies   // the memory role releases published slots (client_release.go), or nil
	trust          *retireTrust // lets the producer retire claims (client_retire.go), or nil
	carrier        Carrier
	early          earlyDurable
	stated         statedDurable
	returns        returns // completed, under serial.Sequence
	floor          returnFloor
	clients        bool // the client path: REQUESTs reach the Machine
	isolateRetries bool
	syncRoute      *syncRoute // optional, under the stream lock
	ended          endedSessions
	hold           slotHold
	runs           *closureRuns            // the one order of writes and transactions, or nil
	full           admissionFull           // requests denied because budget had no room
	wish           atomic.Pointer[cutWish] // the checkpoint producer waits for a cut (client_checkpoint.go)
}

// memoryLimits bound A's memory-recipient retention per closure.
var memoryLimits = func() admission.Limits {
	r := admission.Resources{Bytes: 64 << 20, Operations: 64, OwnerRAM: 64 << 20, Dependencies: 64 << 20}
	return admission.Limits{Global: r, PerPeer: r, PerVolume: r}
}()

// memoryLimits are the limits of A's memory role. With requests that resume they hold
// the three acceptances (prepared, choice, result) of every claim that the view
// takes, and with client barriers each of those that A takes. A memory role that is full
// refuses after the grant, which leaves the slot open for ever; the view refuses before it. A view that retires claims (client_retire.go)
// does so only for slots that the role released before, so the role never holds more slots
// than the view has claims.
func (s *roleState) memoryLimits() admission.Limits {
	l := memoryLimits
	if s.cfg.resumes() {
		held := 3 * uint64(s.cfg.Limits.Claims)
		if s.cfg.barriers {
			held += uint64(s.cfg.barrierLimit)
		}
		for _, r := range []*admission.Resources{&l.Global, &l.PerPeer, &l.PerVolume} {
			r.Operations = max(r.Operations, held)
		}
	}
	return l
}

// build constructs A's closure state for authority a.
func (s *roleState) build(ctx context.Context, a record.NormalAuthority) (*closure, error) {
	if len(a.Volumes) != 1 {
		return nil, fmt.Errorf("normalnode: one closure volume per authority: %w", fsapi.Unsupported)
	}
	if s.cfg.Trust == nil {
		return nil, fmt.Errorf("normalnode: no trust delegate for A's committed view")
	}
	hash, err := record.NormalAuthorityHash(a)
	if err != nil {
		return nil, err
	}
	if err := s.secondErrUnder(hash); err != nil {
		return nil, err // no second view beside a held one, or after one that published
	}
	if err := s.spentErr(hash); err != nil {
		return nil, err
	}
	c := &closure{hash: hash, frames: sequencer.NewFrameStore(), carrier: s.carrier(), clients: s.cfg.resumes()}
	c.hold.boundRoomWait = s.cfg.boundRoomWait
	c.floor.on = s.cfg.floors
	c.isolateRetries = s.cfg.isolateRetries && s.cfg.runs == nil
	c.budget = s.cfg.Budget // one budget for the view and the Machine
	if s.cfg.runs != nil {
		c.runs = &closureRuns{partner: a.OwnerPartner, carrier: s.cfg.Carrier.(orderCarrier), held: s.cfg.runs.held, looked: func() error { return s.order.repl.everyNodeLooked(hash) }}
		c.runs.unasked.Store(&errNotLooked)
		c.runs.stopOwn = func() { s.stopOwnOrigin(c) }
		c.runs.sweep = func() { c.runs.swept(c.checkHolder(time.Now, time.Hour)) }
	}
	baseline, err := s.view(ctx, a, c)
	if err == nil {
		err = s.stream(ctx, a, c)
	}
	if err == nil {
		err = s.sequencer(a, c, baseline)
	}
	if err != nil {
		c.release() // a partial build keeps no view reservation or journal
		return nil, err
	}
	return c, nil
}

// baseline is what the authority begins from: with runs what was recovered, else, and if
// there was nothing before it, this node's committed state.
func (s *roleState) baseline(ctx context.Context, a record.NormalAuthority) (storage.Snapshot, storage.Limits, record.Hash, error) {
	if s.cfg.runs == nil {
		return s.captured(ctx, a)
	}
	h, err := s.beginning(a)
	if err != nil {
		return storage.Snapshot{}, storage.Limits{}, record.Hash{}, err
	}
	if h.history == nil {
		return s.captured(ctx, a)
	}
	return h.history.Images()[0], h.limits, h.history.Baseline(), nil
}

// used are the operations of before what baseline returns, where its files have no receipts.
func (s *roleState) used(a record.NormalAuthority) ([]fsapi.UUID, error) {
	if s.cfg.runs == nil {
		return nil, nil
	}
	h, err := s.beginning(a)
	if err != nil || h.history == nil {
		return nil, err
	}
	return h.history.Used(), nil
}

// captured captures this node's committed state, and names it. The first authority behind a rollback begins with the files of that in its place.
func (s *roleState) captured(ctx context.Context, a record.NormalAuthority) (snapshot storage.Snapshot, limits storage.Limits, hash record.Hash, err error) {
	if on, _ := a.Runs(); on && record.RestoredAuthority(a) {
		return s.restoredFiles(ctx, a)
	}
	if ac, ok := s.cfg.Committed.(AuthorityCommitted); ok {
		snapshot, limits, err = ac.BaselineFor(ctx, a)
	} else {
		snapshot, limits, err = s.cfg.Committed.Baseline(ctx)
	}
	if err != nil {
		return snapshot, limits, hash, fmt.Errorf("normalnode: committed baseline: %w", err)
	}
	hash, err = baselineHash(snapshot, limits)
	return snapshot, limits, hash, err
}

// view builds the committed view over A's captured baseline and its planner.
func (s *roleState) view(ctx context.Context, a record.NormalAuthority, c *closure) (record.Hash, error) {
	if err := nextview.CheckStated(a, s.cfg.NamelessEnd, s.cfg.runs != nil); err != nil {
		return record.Hash{}, err
	}
	after, begins := s.succeeds(c.hash), s.baseline
	if after != nil && after.view != nil {
		begins = after.begins
	}
	snapshot, limits, baseline, err := begins(ctx, a)
	if err != nil {
		return record.Hash{}, err
	}
	if c.runs != nil {
		c.runs.limits = limits
	}
	trust := after.trust(s.cfg.Trust, snapshot)
	if s.cfg.holds != nil {
		c.trust = &retireTrust{inner: trust}
		trust = c.trust
	}
	if c.verifier, err = verify.New(verify.Config{Authority: a, Frames: c.frames, Delegate: trust, Transactions: c.runs.verifies()}); err != nil {
		return record.Hash{}, err
	}
	var generation fsapi.UUID
	if _, err := rand.Read(generation[:]); err != nil {
		return record.Hash{}, err
	}
	limit := s.cfg.Limits
	used, err := s.used(a)
	if err != nil {
		return record.Hash{}, err
	}
	config := logicalview.Config{Authority: a, Generation: generation, Baseline: []storage.Snapshot{snapshot}, Used: used, Budget: c.budget, Verifier: c.verifier, Domains: s.cfg.runs.inventory(), Limits: limit, NamelessEnd: s.cfg.NamelessEnd}
	if c.view, err = after.opens(ctx, config); err != nil {
		return record.Hash{}, fmt.Errorf("normalnode: committed view: %w", err)
	}
	c.permissionView = s.cfg.PermissionView
	if c.permissions, err = fsservice.NewUnixPermissions(c.permissionView); err != nil {
		return record.Hash{}, err
	}
	c.planner, err = fsservice.NewLogicalPlanner(fsservice.LogicalConfig{View: c.view, Permissions: c.permissions})
	return baseline, err
}

// stream opens A's journal as its shared stream and the PUBLISHED history.
func (s *roleState) stream(ctx context.Context, a record.NormalAuthority, c *closure) error {
	stream := originStream(a, s.local.Node, s.cfg.Journal)
	src, next, err := s.cfg.Journals.Open(ctx, stream)
	if err != nil {
		return fmt.Errorf("normalnode: A's journal: %w", err)
	}
	c.source = &fencedSource{source: src}
	if c.serial, err = serialOver(stream, next, c.source); err != nil {
		return err
	}
	if err = s.takeGate(c); err != nil {
		return err
	}
	if c.runs != nil || s.cfg.reserveSnapshots {
		if err = s.reserve(ctx, a, c); err != nil {
			return err
		}
	}
	if err = c.reserveAnswers(a); err != nil {
		return err
	}
	if c.published, err = NewPublishedLog(c.carrier); err == nil && c.clients {
		c.published.frames = c.frames
	}
	return err
}

// sequencer builds the Machine and A's memory recipient for remote origins.
// The Machine publishes through publishingView (R20).
func (s *roleState) sequencer(a record.NormalAuthority, c *closure, baseline record.Hash) error {
	var err error
	var planner sequencer.Planner = c.planner
	if s.cfg.planner != nil {
		planner = s.cfg.planner(c.planner)
	} else if s.cfg.exactWrites != nil {
		planner = clientWrites{c.planner, s.cfg.exactWrites}
	}
	view := publishingView{View: c.view, log: c.published}
	if c.trust != nil {
		view.later = func() bool { return s.makesRoom(c) }
		if c.runs != nil {
			view.starts, view.later = true, func() bool { return s.order.repl.roomBelowStarts(c.hash) }
			c.runs.later = view.later
			c.runs.stopAt = func() uint64 { return s.order.repl.lastSlot(c.hash) }
		}
	}
	config := sequencer.Config{Authority: a, Closure: hex.EncodeToString(a.Closure[:]), Stream: c.serial.Stream(), Baseline: baseline,
		Planner: planner, View: view, Verifier: c.verifier, Ledger: c.serial.Ledger(), Frames: c.frames, Network: c.published, Budget: c.budget,
		Exact: c.clients || s.cfg.ExactRequests, Issued: c.issued}
	if c.runs != nil {
		err = s.machineWithRuns(a, c, config)
	} else {
		if config.Network, err = s.syncsOver(c, c.published); err != nil {
			return err
		}
		c.machine, err = sequencer.New(config)
	}
	if err != nil {
		return err
	}
	c.published.base, c.gaveRun = c.machine.Base, func() bool { return c.machine.GaveRun() || c.machine.Unfinished() != nil }
	m := memory.Config{Self: s.local, Authority: a, Baseline: baseline, Limits: s.memoryLimits(), Stream: memoryStream{c.serial, s.local}}
	if c.runs != nil {
		m.OneOrder = c.runs.order
	}
	if s.cfg.holds != nil {
		c.copies = &ownCopies{self: s.local, holds: s.cfg.holds, end: s.cfg.copyEnd}
		m.Coverage = c.copies
	}
	c.recipient, err = memory.New(m)
	return err
}

// syncsOver is n with the syncs of remote origins, where the client path has them.
func (s *roleState) syncsOver(c *closure, n sequencer.Network) (sequencer.Network, error) {
	if !s.cfg.barriers {
		return n, nil
	}
	link, ok := c.carrier.(*SessionCarrier)
	if !ok {
		return nil, fmt.Errorf("client Sync needs the session carrier")
	}
	c.syncRoute = &syncRoute{Network: n, link: link, holds: &c.hold.sync}
	return c.syncRoute, nil
}

// readConfig serves reads from the same committed view the Machine feeds.
func (c *closure) readConfig() sequencer.ReadConfig {
	return sequencer.ReadConfig{View: c.view, Observer: c.planner, PermissionView: c.permissionView, Permissions: c.permissions, History: c.published, Base: c.machine.Base(), Unfinished: c.machine.Unfinished, Admit: c.serial.enter}
}

func originStream(a record.NormalAuthority, node, journal fsapi.UUID) record.OriginStream {
	v := a.Volumes[0]
	return record.OriginStream{Cluster: a.Cluster, Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, Origin: node, Journal: journal}
}

// memoryStream places A's acceptances (as M) at the next position of A's own
// stream; it is only used inside serial.Sequence.
type memoryStream struct {
	serial *SerialStream
	self   record.Launch
}

func (m memoryStream) Next(history record.OriginStream, creator record.Launch) (record.OriginStream, uint64, error) {
	if creator != m.self || history.Volume != m.serial.Stream().Volume {
		return record.OriginStream{}, 0, fmt.Errorf("normalnode: acceptance for a foreign creator or history")
	}
	return m.serial.Stream(), m.serial.Next(), nil
}

// pump lets the Machine dispatch until it is idle or holds an outstanding
// slot; it runs inside serial.Sequence.
//
// A lost grant, denial or barrier cut is an error only for own, the
// request whose step this is (zero: none). Any other step is that of another
// node, whose published write must be answered whatever became of this one. The
// carrier ends the session that lost the message; a grant's slot stays open, as
// for any grant that is lost.
func (c *closure) pump(ctx context.Context, own record.UUID) (sequencer.Event, error) {
	var e sequencer.Event
	for range 64 {
		c.withdrawEnded() // a session may end while this step runs
		c.offerCut(ctx)
		var err error
		e, err = c.machine.Step(ctx)
		// The next message or holder tick tries the same head again. Stop
		// dispatching here so this step can deliver the previous answer.
		if err != nil && c.isolateRetries && ctx.Err() == nil {
			if waiting, ok := sequencer.WaitingOnRetry(err); ok && waiting.Operation != own {
				return waiting, nil
			}
		}
		unsent := e.Kind == sequencer.Granted || e.Kind == sequencer.Denied || e.Kind == sequencer.BarrierIssued
		if err != nil && (!unsent || e.Operation == own) {
			return e, err
		}
		if e.Kind == sequencer.Idle || e.Kind == sequencer.Waiting {
			return e, nil
		}
		c.runs.stepped()
	}
	return e, nil
}

// buildOrigin builds this node's origin on its first READY session with M.
// It runs under the replication lock; a failure keeps the session unready.
func (s *roleState) buildOrigin(a record.NormalAuthority, hash record.Hash, session fsapi.UUID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.origin != nil && s.origin.hash == hash {
		return nil // one origin per install, even after its session closed
	}
	s.own.Store(nil)
	s.origin.release()
	var source *fencedSource
	if stream := originStream(a, s.local.Node, s.cfg.Journal); s.cfg.successors && keepsNoCopy(a, stream.Volume, s.local.Node) && s.secondDisk(a, stream) == nil {
		return errNoSecondDisk
	}
	cfg := origin.Config{Authority: a, Stream: originStream(a, s.local.Node, s.cfg.Journal), Launch: s.local, Session: session, Peer: s.carrier(), Resume: s.cfg.resumes()}
	if err := s.configureOrigin(&cfg, hash); err != nil {
		return err
	}
	if s.local == a.Sequencer {
		if s.closure == nil || s.closure.hash != hash {
			return fmt.Errorf("%w: owner origin without A's closure", ErrNotReady)
		}
		cfg.Shared = ownerStream{s.closure.serial}
		cfg.Evidence = s.cfg.runs != nil // A reads its own frames as the evidence of its slot (run_own.go)
	} else {
		src, next, err := s.cfg.Journals.Open(context.Background(), cfg.Stream)
		if err != nil {
			return fmt.Errorf("normalnode: origin journal: %w", err)
		}
		source = &fencedSource{source: src, room: s.cfg.room}
		if _, shared := src.(*SharedJournal); shared {
			serial, err := serialOver(cfg.Stream, next, source)
			if err != nil {
				return err
			}
			cfg.Shared, cfg.RemoteShared = remoteStream{serial, source}, true
		} else {
			cfg.Source, cfg.Next = source, next
		}
	}
	if s.local != a.Sequencer {
		cfg.Covered = s.secondDisk(a, cfg.Stream)
	}
	o, err := origin.New(cfg)
	if err != nil {
		return err
	}
	s.origin = &boundOrigin{origin: o, hash: hash, session: session, source: source}
	s.bindOwn(a, hash, session)
	return nil
}

func (s *roleState) configureOrigin(cfg *origin.Config, hash record.Hash) error {
	if s.cfg.barriers && s.local != cfg.Authority.Sequencer {
		link, ok := cfg.Peer.(*SessionCarrier)
		if !ok {
			return fmt.Errorf("client Sync needs the session carrier")
		}
		cfg.Peer = syncPeer{link}
	}
	if s.cfg.rights != nil { // else Right stays nil, and nobody is asked
		right, err := s.rights[hash].of(fence.OriginChoice)
		if err != nil {
			return err
		}
		cfg.Right = right
	}
	return nil
}

// fencedSource is a journal source that refuses every append once fenced:
// a released closure or origin can never write its journal again, so a
// rebuilt one is the only writer (segment.OriginSource needs exactly one
// instance per directory and holds no handle to close).
type fencedSource struct {
	source origin.Source
	fenced atomic.Bool

	// room is asked before this node's origin asks for a grant, nil on A's own source.
	// expected are the grants that may still come. The origin's lock guards it.
	room     *diskRoom
	expected int
}

func (f *fencedSource) Append(ctx context.Context, frame []byte) (record.NormalRef, error) {
	if f.fenced.Load() {
		return record.NormalRef{}, fmt.Errorf("%w: journal of a released role", ErrNotReady)
	}
	ref, err := f.source.Append(ctx, frame)
	if err == nil && f.room != nil && ref.Kind == record.NormalFragmentKind && f.expected > 0 {
		f.expected-- // as the source counts
	}
	return ref, err
}

// Admits forwards sequencer.Admitter.
func (f *fencedSource) Admits(frame []byte) error {
	if a, ok := f.source.(sequencer.Admitter); ok {
		return a.Admits(frame)
	}
	return nil
}

// KeepRun forwards sequencer.Reserver.
func (f *fencedSource) KeepRun(room segment.RunRoom) (func(), error) {
	if f.fenced.Load() {
		return nil, fmt.Errorf("%w: journal of a released role", ErrNotReady)
	}
	if r, ok := f.source.(sequencer.Reserver); ok {
		return r.KeepRun(room)
	}
	return nil, fmt.Errorf("normalnode: a journal that keeps no room for runs: %w", segment.ErrNeverFits)
}

// ExpectGrants forwards origin.GrantRoom, unless one grant more is below the write floor of
// this node's disk. That is before the request is sent, so nobody opens a slot for it.
func (f *fencedSource) ExpectGrants(n int) error {
	if n > f.expected {
		if err := f.room.begin(context.Background(), n); errors.Is(err, fsapi.NoSpace) {
			return fmt.Errorf("%w: %w", segment.ErrNoRoom, err)
		} else if err != nil {
			return err
		}
	}
	if g, ok := f.source.(origin.GrantRoom); ok {
		if err := g.ExpectGrants(n); err != nil {
			return err
		}
	}
	f.expected = n
	return nil
}

// release fences A's journal after any running Machine or origin placement
// (it waits for the stream lock) and closes the committed view, which
// returns its budget reservation. It reports whether the view closed: a view
// still holding claims, handles or readers stays open (logicalview.Store.Close
// keeps uncertain state for inspection) and keeps its reservation; the
// caller holds such a closure (roleState.held) instead of dropping it.
func (c *closure) release() bool { return c.releaseUnder(false) }

// releaseUnder is release. With succeeded the authority of c has a successor on this node (succession.replaces), and what the view
// retains is no proof of anything any more.
func (c *closure) releaseUnder(succeeded bool) bool {
	if c == nil {
		return true
	}
	c.runs.close() // before the lock, which it takes
	if c.serial != nil {
		c.serial.mu.Lock() // no Machine call or origin placement is running
		defer c.serial.mu.Unlock()
	}
	if c.source != nil {
		c.source.fenced.Store(true)
	}
	c.runs.letTrim()
	// Under the lock and behind the fence: this Machine gives out nothing more.
	c.spent = c.spent || c.machine != nil && c.machine.Spent()
	if succeeded && c.machine != nil {
		if c.left = c.machine.Abandon(); c.left != nil {
			return false // the budget is that of the next Machine too
		}
		c.runs.leaves()
	}
	if c.view != nil {
		end := c.view.Close
		if succeeded {
			end = c.view.CloseSucceeded
		}
		if end() != nil {
			return false
		}
	}
	if c.answers != nil {
		_ = c.answers.Release() // with the view the closure goes, and its table
		c.answers = nil
	}
	return true
}

// release revokes the origin (waiting for its handlers) and fences the
// journal it owns; the owner origin writes A's stream, fenced with A's
// closure.
func (b *boundOrigin) release() {
	if b == nil {
		return
	}
	b.origin.Revoke(fmt.Errorf("role state released"))
	if b.source != nil {
		b.source.fenced.Store(true)
	}
}

// reset releases the roles of an earlier install. The origin is
// released (its session ended with the install), but for A's own origin with runs,
// which is kept with A's closure (keepsOwnOrigin). A's closure is kept only
// when keep names its authority: a re-install of the identical authority
// keeps A's Machine, committed view and published history, which readers'
// AtLeast cuts still name. Replication calls it with the new authority
// before each install, with no hash after a failed one, and on Close.
//
// A released closure whose view does not close (it still retains published
// claims, which only retirement against a verified durable replacement may
// release, RC/W) is held: fenced, unreachable, its reservation still
// counted, and retried on every later reset. It is never dropped silently. One that
// published an ordinary write leaves gone behind, whether it closed or not. The cut of a
// transaction does not: with runs the next authority begins from what the recovery proves
// of the disks, not from an empty view (answers.wrote).
func (s *roleState) reset(keep record.Hash) { s.resetFor(keep, s.succeeds(keep)) }

// resetFor is reset before the look of an install with runs, which keeps nothing, for an authority that begins with next.
func (s *roleState) resetFor(keep record.Hash, next *succession) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.keepsOwnOrigin(keep) {
		s.own.Store(nil)
		s.origin.release()
		s.origin = nil
	}
	s.unwatch()
	if s.closure != nil && (keep == (record.Hash{}) || s.closure.hash != keep) {
		s.held = append(s.held, s.closure)
		s.closure = nil
	}
	if s.closure == nil {
		s.order.end.Store(nil)
	}
	kept := s.held[:0]
	for _, c := range s.held {
		closed := c.releaseUnder(next.replaces(c.hash)) // it waits for a publication that runs
		if c.spent {
			s.spend(c.hash)
		}
		if c.published.wrote() {
			if s.gone == nil {
				s.gone = map[record.Hash]bool{}
			}
			s.gone[c.hash] = true
		}
		if !closed {
			if c.passes = next.replaces(c.hash); c.passes {
				c.restart = nil
			} else {
				c.restart = c.runs.reserved(c.hash) // after release, which has the stream lock
			}
			kept = append(kept, c)
		}
	}
	clear(s.held[len(kept):])
	s.held = kept
	if next != nil && (next.view != nil || next.runs != nil && next.runs.start != nil) && s.closure == nil { // its roles are about to be built, not kept
		s.producer.Load().startsOver()
		if r := s.order.repl; r != nil {
			r.retired.startsOver()
		}
	}
}

// keepsOwnOrigin reports that a reset for keep keeps the origin: it is A's own origin with
// runs, and A's closure of the same authority is kept. The slot of an own write is in the
// Machine of that closure, and only this origin has what ends it, the choice and the result;
// a new origin would know nothing of the slot, which would stay open for good (A1 of the
// review of 4d-4g part 2; part 8 of the transactions, item 6). Its sessions ended with the
// install, so it is away, and returns on the next READY session with B. The caller has s.mu.
func (s *roleState) keepsOwnOrigin(keep record.Hash) bool {
	return s.cfg.runs != nil && keep != (record.Hash{}) && s.origin != nil && s.origin.hash == keep &&
		s.closure != nil && s.closure.hash == keep // only A has a closure
}

// errHeld refuses a new closure while a released one is still held.
var errHeld = fmt.Errorf("normalnode: A's released closure still retains published claims; retirement is RC/W: %w", fsapi.Busy)

// stillRead is an errHeld that passes: the view of an authority with a successor here closes with its last reader (releaseUnder).
type stillRead struct{}

func (stillRead) Error() string {
	return "normalnode: somebody still reads or pins a file of the authority before, whose view closes with the last of them. This passes, and the node must not be started again for it"
}

func (stillRead) Unwrap() error { return errHeld }

// heldErr reports whether a released closure is still held. One whose view a transaction
// keeps says so (restartWait): a retirement gives the others back, and nothing gives that one.
func (s *roleState) heldErr() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.held {
		if c.restart != nil {
			return c.restart
		}
		if c.left != nil {
			return fmt.Errorf("%w: what its Machine has of the budget does not come back: %w", errHeld, c.left)
		}
		if c.passes {
			return stillRead{}
		}
	}
	if len(s.held) > 0 {
		return errHeld
	}
	return nil
}

// errGone refuses a view after one that published (task 9d5, 6c5a). A new one starts at
// the empty baseline: no claim, no cut, slots from 1, over acknowledged data. Until the
// view retires, the claims alone prevent that (errHeld). With all of them retired the old
// view closes, and the check of the disk (CheckEarlierData) lets the same authority pass.
// It holds until a view can be restored from a checkpoint (6e). A view that a takeover left begins at everything that was
// published before it, so it is no such second view (succession.replaces).
var errGone = fmt.Errorf("normalnode: A's view of this lifetime has published and is gone; another would start empty over its data: %w", fsapi.Busy)

// errSpent refuses a second Machine under an authority whose first one gave out a slot,
// a run's included, or may have (Machine.Spent; C4 of the review of r15 slice 4a): it
// would give serial 1 again. Only a new authority goes on. Unlike errGone it also knows a
// slot that was never published.
var errSpent = fmt.Errorf("normalnode: A's Machine of this authority gave out a slot and is gone; another would give the same serials again: %w", fsapi.Busy)

// spend remembers an authority whose Machine is gone, for the life of the process. The
// caller holds mu.
func (s *roleState) spend(hash record.Hash) {
	if s.spent == nil {
		s.spent = map[record.Hash]bool{}
	}
	s.spent[hash] = true
}

func (s *roleState) spentErr(hash record.Hash) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.spent[hash] {
		return errSpent
	}
	return nil
}

// secondErrUnder reports why A builds no view now under the authority hash, zero for one that no takeover brought. An exit does not ask it (heldErr).
func (s *roleState) secondErrUnder(hash record.Hash) error {
	if err := s.heldErr(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.succeeds(hash)
	for old := range s.gone {
		if !next.replaces(old) {
			return errGone
		}
	}
	return nil
}

// secondErrBehind is secondErrUnder for the one that a takeover would make behind the authority hash, which is installed: that one begins
// at what every authority of its line published, so an A that stayed once can stay again.
func (s *roleState) secondErrBehind(hash record.Hash) error {
	if err := s.heldErr(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.succeeds(hash)
	for old := range s.gone {
		if old != hash && !now.replaces(old) {
			return errGone
		}
	}
	return nil
}
