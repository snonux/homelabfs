package fsservice

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"
	"sync/atomic"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/storage"
)

// TransactionChange names what a committed transaction makes stale in a cache:
// every changed object and every changed name.
type TransactionChange struct {
	ID      fsapi.TransactionID
	Objects []fsapi.ObjectID
	Names   []TransactionName
}

// TransactionName is one changed directory entry.
type TransactionName struct {
	Parent fsapi.ObjectID
	Name   string
}

// TransactionBarrier is one cache domain's half of the view barrier. Hold
// returns evidence only once no reply built from the old cut can still reach
// the domain and none of change is cached there. The view admits no new
// observation from before the call until publication, so a domain that serves
// only from observations cannot refill with old data. An error keeps the
// committed transaction invisible and PENDING; a same-ID Execute calls Hold
// again. Hold must honour ctx and must not call the TransactionService.
type TransactionBarrier interface {
	Hold(context.Context, TransactionChange) (record.Hash, error)
}

// TransactionCache binds one domain of the view's inventory to its barrier.
type TransactionCache struct {
	Domain  logicalview.Domain
	Barrier TransactionBarrier
}

// TransactionCarrier takes a message for another launch, here always the
// memory holder B. Send must not block and must not call the service back
// before it returns. Loss, repeats and any order are allowed: a same-ID retry
// or a Cancel sends the newest message again.
type TransactionCarrier interface {
	Send(origintxn.Message) error
}

// TransactionCuts is A's record of the cuts that a reader may name
// (docs/spec/Transactions/07-one-order-visible-cuts.md). A transaction has one, that of its
// COMMITTED COMPLETE; no other phase slot is ever handed to it. It is called under the
// service's lock and may not wait.
type TransactionCuts interface {
	// Note records cut before the view shows it. It reports whether this call added it.
	// An error refuses the publication: the view is not asked then.
	Note(cut record.SelectedRef) (added bool, err error)
	// TakeBack removes a cut that Note added and that the view then refused.
	TakeBack(cut record.SelectedRef)
}

// TransactionLog is A's origin journal, which can prove what it does not hold.
type TransactionLog interface {
	origintxn.Log
	// Empty reports whether the log holds no frame of a phase slot, one of another
	// authority or an unsynced one included. A log that is a stream with other frames
	// too leaves those out. An error means unknown.
	Empty() (bool, error)
	// Holds reports whether any frame, an unsynced one included, belongs to a
	// slot of authority (origintxn.HoldsAuthority). An error means unknown.
	Holds(authority record.Hash) (bool, error)
}

// TransactionConfig builds the service of the sequencer node A for requests it
// receives itself: A is sequencer and origin, B the distinct memory holder.
//
// NewTransactionService asks Log itself whether it is empty; a chain with a
// history is built by ResumeTransactionService instead. FreshHistory is the
// caller's assertion for what the service cannot see: that no transaction ever
// ran under Authority with another log, and that nobody else uses Log and the
// Journals streams.
// Gate is required: a caller without one could not be quiesced for a snapshot.
//
// Order is the one that gives out all slots of the closure (sequencer.Machine), Place
// writes A's frames through it, and Room keeps what a run needs beside its turn. Lock is A's
// one stream lock: the engine, both roles of A and each call of the Order run under it. The
// service takes it itself, so no caller of the service may hold it. After each step of the
// Order the caller calls Advance.
type TransactionConfig struct {
	View         *logicalview.Store
	Authority    record.NormalAuthority
	Baseline     record.Hash
	Journals     origintxn.Journals
	Log          TransactionLog
	Carrier      TransactionCarrier
	Views        []TransactionView
	Caches       []TransactionCache
	FreshHistory bool
	Gate         TransactionGate
	Order        origintxn.Order
	Room         origintxn.Gate
	Place        origintxn.Placer
	Lock         sync.Locker
	// Cuts is told of each transaction's one cut around the view's step that shows it. Nil:
	// nobody keeps the cuts, as without a read server that verifies what a reader names.
	Cuts TransactionCuts
	// Stuck says why the closure's holder may never end, or nil: with one order for all
	// grants the Machine's (sequencer.Machine.Stuck). Nil: nothing is ever stuck.
	Stuck func() error
	// Stopped says why a takeover ended A's part, or nil. The service asks it under Lock at the
	// beginning of each call, and then fails for good. Whoever sets it lets no frame be written
	// in a call that begins with an error. Nil: nothing stops it.
	Stopped func() error

	Clock  fsapi.Clock
	Random io.Reader
	// NewID gives the ID of each operation of the service, never one twice. Nil: one from Random.
	NewID func() (fsapi.UUID, error)

	StorageLimits storage.Limits
	LogicalBytes  int64
	// Requests bounds the requests that no retirement floor covers yet,
	// Sessions the sessions. CLOSED ones count for good, over restarts too:
	// their IDs must stay refused, and each successor protects their records
	// again. A restart with a higher limit admits new ones. The chain's frames
	// stay in RAM for the service's lifetime.
	Requests, Sessions int
}

// TransactionService implements fsapi.TransactionService over the all-origin
// phase engine and the owner RAM view. The daemon's roles construct it, behind a switch
// that is off by default (normalnode, ReplicationConfig.Transactions).
//
// It fails closed for good on the first journal, engine or publication
// failure: no further message leaves, every waiter gets INDETERMINATE, and a
// view whose gate is shut stays shut.
type TransactionService struct {
	mu       sync.Locker // TransactionConfig.Lock
	config   TransactionConfig
	ctx      context.Context
	cancel   context.CancelFunc
	wg       sync.WaitGroup
	self     record.Launch
	seq      *origintxn.Sequencer
	origin   *origintxn.Origin
	planner  *transactionPlanner
	log      *latchedLog
	sessions map[fsapi.SessionID][]*fsapi.Completion[fsapi.SessionOutcome]
	affinity bool
	requests map[fsapi.TransactionID]*transactionRequest
	open     map[fsapi.TransactionID]*transactionRequest
	barrier  *transactionBarrierRun
	last     *origintxn.Message
	failed   error
	closed   bool
	left     atomic.Pointer[reservedTransaction]

	// authorities holds every one whose receipts this service answers from.
	authorities map[record.Hash]record.NormalAuthority
	resumed     chan struct{}            // closed when no resumption is open
	earlier     map[fsapi.SessionID]bool // the sessions that came with the history
	retirements []retirementWaiter
}

type transactionRequest struct {
	recovered bool // from the history of an earlier authority
	original  fsapi.OriginalRequest
	terminal  *fsapi.TransactionOutcome
	waiters   []*fsapi.Completion[fsapi.TransactionOutcome]
	conflicts []*fsapi.Completion[fsapi.TransactionOutcome]
}

// transactionBarrierRun is the view barrier of the reservation's holder.
type transactionBarrierRun struct {
	id      fsapi.TransactionID
	change  TransactionChange
	drained <-chan struct{}
	stalled bool
}

var _ fsapi.TransactionService = (*TransactionService)(nil)

// latchedLog keeps the journal's first error: after a failed append or sync
// the durable suffix is unknown, so nothing may be written behind it.
type latchedLog struct {
	log origintxn.Log
	err error
}

func (l *latchedLog) Append(frame []byte) error {
	if l.err == nil {
		l.err = l.log.Append(frame)
	}
	return l.err
}

func (l *latchedLog) Sync() error {
	if l.err == nil {
		l.err = l.log.Sync()
	}
	return l.err
}

// NewTransactionService checks the binding of view, authority, views and
// domains, and starts nothing: no goroutine, file or listener.
func NewTransactionService(c TransactionConfig) (*TransactionService, error) {
	if !c.FreshHistory {
		return nil, fmt.Errorf("%w: a new chain needs its history asserted empty", fsapi.Unsupported)
	}
	s, err := buildTransactionService(c, func(cfg origintxn.Config) (*origintxn.Sequencer, error) {
		if empty, err := c.Log.Empty(); err != nil {
			return nil, fmt.Errorf("read the transaction log: %w", err)
		} else if !empty {
			return nil, fmt.Errorf("%w: the transaction log holds a history", fsapi.Unsupported)
		}
		if err := unused(c.View); err != nil {
			return nil, err
		}
		return origintxn.NewSequencer(cfg)
	})
	if err != nil {
		return nil, err
	}
	close(s.resumed)
	return s, nil
}

// unused refuses a view that shows a slot already: the Order of a new chain has given out
// none, for the service is built before the Order gets its first request.
func unused(view *logicalview.Store) error {
	o, err := view.Begin(context.Background())
	if err != nil {
		return err
	}
	cut, err := o.Cut()
	if err := errors.Join(err, o.Close()); err != nil {
		return err
	}
	if cut != nil {
		return fmt.Errorf("%w: the view shows slots of another chain", fsapi.Unsupported)
	}
	return nil
}

func buildTransactionService(c TransactionConfig, chain func(origintxn.Config) (*origintxn.Sequencer, error)) (*TransactionService, error) {
	if c.View == nil || c.Journals == nil || c.Log == nil || c.Carrier == nil || c.Gate == nil || c.Order == nil || c.Room == nil || c.Place == nil || c.Lock == nil || len(c.Views) == 0 || c.Requests < 0 || c.Sessions < 0 || c.LogicalBytes < 0 {
		return nil, fsapi.Invalid
	}
	hash, err := record.NormalAuthorityHash(c.Authority)
	if err != nil {
		return nil, err
	}
	if hash != c.View.AuthorityHash() {
		return nil, fmt.Errorf("%w: the view serves another authority", fsapi.Stale)
	}
	if err := c.View.AdmitsTransactions(); err != nil {
		return nil, err
	}
	if c.Clock == nil {
		c.Clock = fsapi.WallClock{}
	}
	if c.Random == nil {
		c.Random = rand.Reader
	}
	if c.NewID == nil {
		c.NewID = func() (id fsapi.UUID, err error) {
			if _, err = io.ReadFull(c.Random, id[:]); err == nil {
				id[6], id[8] = id[6]&15|64, id[8]&63|128
			}
			return id, err
		}
	}
	if c.LogicalBytes == 0 {
		c.LogicalBytes = 64 << 20
	}
	if c.Requests == 0 {
		c.Requests = 256
	}
	if c.Sessions == 0 {
		c.Sessions = 16
	}
	views, err := transactionViews(c)
	if err != nil {
		return nil, err
	}
	domains, err := transactionDomains(c)
	if err != nil {
		return nil, err
	}
	c.Views, c.Caches = slices.Clone(c.Views), slices.Clone(c.Caches)
	ctx, cancel := context.WithCancel(context.Background())
	planner := &transactionPlanner{ctx: ctx, view: c.View, views: views, clock: c.Clock, limits: c.StorageLimits, logicalBytes: c.LogicalBytes, cuts: c.Cuts}
	streams := origintxn.NewPlacedStreams(c.Authority.Sequencer, c.Journals, c.Place)
	seq, err := chain(origintxn.Config{Authority: c.Authority, Streams: streams, Journals: c.Journals, Baseline: c.Baseline, Planner: planner, Domains: domains, Order: c.Order, Gate: c.Room})
	if err != nil {
		cancel()
		return nil, err
	}
	planner.chain = seq
	log := &latchedLog{log: c.Log}
	return &TransactionService{mu: c.Lock, config: c, ctx: ctx, cancel: cancel, self: c.Authority.Sequencer, seq: seq, origin: origintxn.NewOrigin(streams, log), planner: planner, log: log,
		sessions: map[fsapi.SessionID][]*fsapi.Completion[fsapi.SessionOutcome]{}, requests: map[fsapi.TransactionID]*transactionRequest{}, open: map[fsapi.TransactionID]*transactionRequest{},
		authorities: map[record.Hash]record.NormalAuthority{hash: c.Authority}, resumed: make(chan struct{})}, nil
}

func transactionViews(c TransactionConfig) (map[fsapi.UUID]TransactionView, error) {
	views := map[fsapi.UUID]TransactionView{}
	for _, v := range c.Views {
		member := slices.ContainsFunc(c.Authority.Volumes, func(m record.NormalVolume) bool { return m.Volume == v.Volume })
		if _, twice := views[v.ID]; twice || !v.ID.Valid() || !member {
			return nil, fmt.Errorf("%w: transaction view", fsapi.Invalid)
		}
		views[v.ID] = v
	}
	return views, nil
}

// transactionDomains requires one barrier for each domain of the view's
// inventory and adds the view's own readers as the reader domain.
func transactionDomains(c TransactionConfig) ([]origintxn.Domain, error) {
	inventory := c.View.Domains()
	if len(c.Caches) != len(inventory) {
		return nil, fmt.Errorf("%w: every cache domain of the view needs its barrier", fsapi.Invalid)
	}
	domains := []origintxn.Domain{{ID: c.View.Generation(), Kind: record.TxnDomainReader}}
	seen := map[fsapi.UUID]bool{c.View.Generation(): true}
	for _, cache := range c.Caches {
		if cache.Barrier == nil || seen[cache.Domain.ID] || !slices.Contains(inventory, cache.Domain) {
			return nil, fmt.Errorf("%w: cache domain", fsapi.Invalid)
		}
		seen[cache.Domain.ID] = true
		domains = append(domains, origintxn.Domain{ID: cache.Domain.ID, Kind: record.TxnDomainCache})
	}
	return domains, nil
}

// Err is the failure that closed the service, if any.
func (s *TransactionService) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.failed
}

// Generation is the published visibility generation.
func (s *TransactionService) Generation() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.seq.Generation()
}

// Close stops the barrier goroutine and answers every waiter INDETERMINATE. It
// resolves nothing: a transaction in progress keeps its view reservation.
func (s *TransactionService) Close() {
	s.End()
	s.wg.Wait()
}

// End is Close without the wait for the barrier goroutine, for a caller with locks that
// others need: a cache domain that does not honour its context keeps that goroutine for as
// long as it is silent. What the domain says after this is not looked at: nothing is
// acknowledged, sent or shown on it.
func (s *TransactionService) End() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	s.abandon()
}

// Reserved names the transaction that has the view's reservation, or ok is false. A service
// that ended or failed keeps it for good: nobody finishes that transaction in this process,
// so its view never closes. commit says that its COMMIT is decided, as far as the service
// was told (an INSTALL of it is protected, or it was adopted as one). False is no word that
// it is not: only the disks say that.
func (s *TransactionService) Reserved() (id record.TxnID, commit, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if a := s.planner.active; a != nil {
		return a.id, a.commit, true
	}
	return record.TxnID{}, false, false
}

// reservedTransaction is what had the view's reservation when the service failed.
type reservedTransaction struct {
	id     record.TxnID
	commit bool
	why    error
}

// Left is Reserved for a service that failed, with why it did. It takes no lock, so a status
// can ask while a disk hangs.
func (s *TransactionService) Left() (id record.TxnID, commit bool, why error) {
	if l := s.left.Load(); l != nil {
		return l.id, l.commit, l.why
	}
	return record.TxnID{}, false, nil
}

// down reports that nothing goes on any more. Every call asks it before it does anything, so
// that is where a takeover ends the service.
func (s *TransactionService) down() bool {
	if s.failed == nil && !s.closed && s.config.Stopped != nil {
		if err := s.config.Stopped(); err != nil {
			s.fail(err)
		}
	}
	return s.closed || s.failed != nil
}

func (s *TransactionService) fail(err error) {
	if s.failed == nil {
		s.failed = err
		if a := s.planner.active; a != nil {
			s.left.Store(&reservedTransaction{a.id, a.commit, err})
		}
		s.abandon()
	}
}

func (s *TransactionService) abandon() {
	s.cancel()
	s.unsure()
}

// unsure answers every waiter INDETERMINATE. It resolves nothing.
func (s *TransactionService) unsure() {
	for id, r := range s.open {
		finish(uncertain(id, fsapi.MissingAuthority), append(r.waiters, r.conflicts...))
		r.waiters, r.conflicts = nil, nil
	}
	for id, waiters := range s.sessions {
		finish(fsapi.SessionOutcome{Session: id, State: fsapi.SessionIndeterminate, Uncertainty: fsapi.MissingAuthority}, waiters)
		s.sessions[id] = nil
	}
	for _, w := range s.retirements {
		finish(fsapi.SessionOutcome{Session: w.session, State: fsapi.SessionIndeterminate, Uncertainty: fsapi.MissingAuthority}, []*fsapi.Completion[fsapi.SessionOutcome]{w.completion})
	}
	s.retirements = nil
}

func uncertain(id fsapi.TransactionID, why fsapi.Uncertainty) fsapi.TransactionOutcome {
	return fsapi.TransactionOutcome{ID: id, State: fsapi.Indeterminate, Uncertainty: why}
}

// finish completes every waiter once. Only this file builds the outcomes, so
// an invalid one is a bug; the waiter then learns nothing false.
func finish[T fsapi.Reply[T]](out T, waiters []*fsapi.Completion[T]) {
	for _, c := range waiters {
		if err := c.Complete(out); err != nil {
			panic(fmt.Sprintf("fsservice: invalid transaction reply: %v", err))
		}
	}
}

func completed[T fsapi.Reply[T]](out T) *fsapi.Completion[T] {
	c := fsapi.NewCompletion[T]()
	finish(out, []*fsapi.Completion[T]{c})
	return c
}

func transactionCredentials(c fsapi.Cred) (record.Credentials, bool) {
	groups := slices.Clone(c.Groups)
	slices.Sort(groups)
	groups = slices.Compact(groups)
	return record.Credentials{UID: c.UID, GID: c.GID, Groups: groups}, len(groups) <= 1024
}

// operation draws a fresh operation ID and claims it for this origin.
func (s *TransactionService) operation() (fsapi.UUID, error) {
	id, err := s.config.NewID()
	if err != nil {
		return id, err
	}
	s.origin.Own(id)
	return id, nil
}

// RegisterSession protects the anchored session's OPEN record, and with the
// first one the closure's affinity manifest.
func (s *TransactionService) RegisterSession(r fsapi.SessionRequest) *fsapi.Completion[fsapi.SessionOutcome] {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := r.Session()
	refuse := func(code fsapi.TransactionCode) *fsapi.Completion[fsapi.SessionOutcome] {
		return completed(fsapi.SessionOutcome{Session: id, State: fsapi.SessionRejected, Code: code})
	}
	if s.down() {
		return completed(fsapi.SessionOutcome{Session: id, State: fsapi.SessionIndeterminate, Uncertainty: fsapi.MissingAuthority})
	}
	switch status := s.seq.Session(id); {
	case status.Closed:
		return completed(fsapi.SessionOutcome{Session: id, State: fsapi.SessionClosed, RetiredThrough: status.Floor})
	case status.Closing:
		return completed(sessionPending(id, status))
	case status.Open:
		return completed(fsapi.SessionOutcome{Session: id, State: fsapi.SessionReady, RetiredThrough: status.Floor})
	}
	if _, known := s.sessions[id]; !known {
		credentials, ok := transactionCredentials(r.Credentials())
		switch {
		case !ok:
			return refuse(fsapi.InvalidInput)
		case !slices.Contains(s.seq.Members(), id.Anchor):
			return refuse(fsapi.PlacementConflict)
		case len(s.sessions) >= s.config.Sessions:
			return refuse(fsapi.ResourceLimit)
		case s.config.Gate.Closed():
			return refuse(fsapi.AuthorityUnavailable)
		}
		if err := s.openSession(id, credentials); err != nil {
			return refuse(refusedCode(err))
		}
	} else {
		s.resend()
	}
	c := fsapi.NewCompletion[fsapi.SessionOutcome]()
	s.sessions[id] = append(s.sessions[id], c)
	s.pump()
	return c
}

func (s *TransactionService) openSession(id fsapi.SessionID, credentials record.Credentials) error {
	operation, err := s.operation()
	if err != nil {
		return err
	}
	return s.seq.Together(func() error {
		if err := s.seq.OpenSession(s.self, operation, id, credentials); err != nil {
			return err
		}
		if s.affinity {
			return nil
		}
		return s.publishAffinity()
	})
}

// missingAffinity publishes the affinity that a crash or the Order left out. Its records
// name a cut, so it waits for the first protected slot of this chain; and it goes when the
// service has come to rest, for a run queued before it may still be refused.
func (s *TransactionService) missingAffinity() bool {
	return !s.down() && len(s.sessions) > 0 && !s.affinity && s.config.Order.Head() != nil && s.publishAffinity() == nil
}

func (s *TransactionService) publishAffinity() error {
	ids := make([]fsapi.UUID, len(s.seq.Members()))
	for i := range ids {
		var err error
		if ids[i], err = s.operation(); err != nil {
			return err
		}
	}
	if err := s.seq.PublishAffinity(s.self, ids); err != nil {
		return err
	}
	s.affinity = true
	return nil
}

// Execute claims a new identity, or joins or answers the known one before any
// path is resolved. A same-bytes retry also drives a stalled exchange again.
func (s *TransactionService) Execute(r fsapi.ExecuteRequest) *fsapi.Completion[fsapi.TransactionOutcome] {
	s.mu.Lock()
	defer s.mu.Unlock()
	original := r.Original()
	id := original.Spec().ID
	if out, ok := s.unanswerable(id); ok {
		return completed(out)
	}
	c := fsapi.NewCompletion[fsapi.TransactionOutcome]()
	if known, ok := s.requests[id]; ok {
		switch {
		case !known.original.Equal(original):
			known.conflicts = append(known.conflicts, c)
			s.settle()
		case known.terminal != nil:
			finish(*known.terminal, []*fsapi.Completion[fsapi.TransactionOutcome]{c})
		default:
			known.waiters = append(known.waiters, c)
			s.resend()
			s.runBarrier()
			s.pump()
		}
		return c
	}
	if code := s.submit(id, original, r.Credentials(), c); code != fsapi.NoFailure {
		return completed(fsapi.TransactionOutcome{ID: id, State: fsapi.Rejected, Code: code})
	}
	s.pump()
	return c
}

// submit hands a new identity to the sequencer. A refusal claims nothing.
func (s *TransactionService) submit(id fsapi.TransactionID, original fsapi.OriginalRequest, cred fsapi.Cred, c *fsapi.Completion[fsapi.TransactionOutcome]) fsapi.TransactionCode {
	if len(s.requests) >= s.config.Requests {
		return fsapi.ResourceLimit
	}
	if s.config.Gate.Closed() {
		return fsapi.AuthorityUnavailable
	}
	credentials, ok := transactionCredentials(cred)
	if !ok {
		return fsapi.InvalidInput
	}
	wire, err := record.DecodeOriginal(original.CanonicalBytes())
	if err != nil {
		return fsapi.InvalidInput
	}
	canonical, err := record.EncodeOriginal(wire)
	if err != nil || sha256.Sum256(canonical) != original.Digest() {
		return fsapi.TransactionIO
	}
	if !s.affinity && !s.missingAffinity() {
		return fsapi.AuthorityUnavailable
	}
	operation, err := s.operation()
	if err != nil {
		return fsapi.TransactionIO
	}
	request := &transactionRequest{original: original, waiters: []*fsapi.Completion[fsapi.TransactionOutcome]{c}}
	s.requests[id], s.open[id] = request, request
	s.seq.Execute(origintxn.Request{Origin: s.self, Operation: operation, Original: wire, Credentials: credentials})
	return fsapi.NoFailure
}

// unanswerable covers a closed service, a retired number and a session this
// history lacks or is retiring.
func (s *TransactionService) unanswerable(id fsapi.TransactionID) (fsapi.TransactionOutcome, bool) {
	if s.down() {
		return uncertain(id, fsapi.MissingAuthority), true
	}
	if s.unusable(id) {
		return fsapi.TransactionOutcome{ID: id, State: fsapi.RetiredID}, true
	}
	status := s.seq.Session(id.Session)
	if !s.opened(id.Session) {
		return uncertain(id, fsapi.MissingHistory), true
	}
	if _, known := s.requests[id]; !known && (status.Closing || id.Number <= status.Target) {
		return uncertain(id, fsapi.DecisionUnresolved), true // behind a floor or close under way
	}
	return fsapi.TransactionOutcome{}, false
}

// GetStatus reports what is protected. It drives nothing.
func (s *TransactionService) GetStatus(r fsapi.IdentityRequest) *fsapi.Completion[fsapi.TransactionOutcome] {
	s.mu.Lock()
	defer s.mu.Unlock()
	return completed(s.status(r.ID()))
}

func (s *TransactionService) status(id fsapi.TransactionID) fsapi.TransactionOutcome {
	if out, ok := s.unanswerable(id); ok {
		return out
	}
	r, ok := s.requests[id]
	if !ok {
		return fsapi.TransactionOutcome{ID: id, State: fsapi.Rejected, Code: fsapi.UnknownID}
	}
	if r.terminal != nil {
		return *r.terminal
	}
	if s.stuck() {
		return uncertain(id, fsapi.MissingAuthority)
	}
	p, ok := s.seq.Progress(id)
	if !ok || !p.Claimed {
		return uncertain(id, fsapi.DecisionUnresolved) // the claim itself is not protected yet
	}
	return fsapi.TransactionOutcome{ID: id, Claimed: true, RequestDigest: r.original.Digest(), State: fsapi.Pending, Stage: p.Stage}
}

// Cancel asks for ABORT and waits for the actual outcome. After the decision
// was issued it only waits; a commit stalled at its barrier answers PENDING.
// Like a retry it drives an exchange that a lost message has stalled.
func (s *TransactionService) Cancel(r fsapi.IdentityRequest) *fsapi.Completion[fsapi.TransactionOutcome] {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := r.ID()
	request := s.requests[id]
	if s.down() || request == nil || request.terminal != nil || s.barrier != nil && s.barrier.id == id && s.barrier.stalled {
		return completed(s.status(id))
	}
	s.seq.Cancel(id)
	c := fsapi.NewCompletion[fsapi.TransactionOutcome]()
	request.waiters = append(request.waiters, c)
	s.resend()
	s.pump()
	return c
}

// Deliver takes a message from the memory holder. The caller has authenticated
// From. An error refuses that message; it closes the service only if a local
// step failed.
func (s *TransactionService) Deliver(m origintxn.Message) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.down() {
		return fsapi.Unavailable
	}
	if m.To != s.self || m.From != s.config.Authority.OwnerPartner {
		return origintxn.ErrRole
	}
	var err error
	switch m.Kind {
	case origintxn.MsgPrepared:
		err = s.origin.Handle(m)
	case origintxn.MsgChoiceAccept, origintxn.MsgResultAccept:
		err = s.seq.Handle(m)
	default:
		return origintxn.ErrRole
	}
	s.pump()
	return err
}

// latched adopts the first failure of the journal, the engine or the planner.
func (s *TransactionService) latched() bool {
	if err := errors.Join(s.log.err, s.seq.Err(), s.planner.err); err != nil {
		s.fail(err)
	}
	return s.down()
}

// pump routes messages until the exchange waits for B, a barrier or nothing,
// then answers what became terminal. The failure check comes before every
// drain: after a failed publication the engine has already queued the grant
// of the COMMITTED result, and that grant must not leave.
func (s *TransactionService) pump() {
	for !s.latched() {
		messages := append(s.seq.Outbox(), s.origin.Outbox()...)
		if len(messages) == 0 {
			s.settle()
			if s.missingAffinity() {
				continue
			}
			return
		}
		for _, m := range messages {
			if s.latched() {
				return
			}
			if err := s.route(m); err != nil {
				s.fail(err)
				return
			}
		}
	}
}

func (s *TransactionService) route(m origintxn.Message) error {
	switch {
	case m.Kind == origintxn.MsgReply:
		return nil // settle reads the sequencer's index instead
	case m.Kind == origintxn.MsgDomain:
		return s.startBarrier(m.ID)
	case m.To != s.self:
		if s.newer(m) {
			s.last = &m
		}
		_ = s.config.Carrier.Send(m) // a lost message: a retry resends it
		return nil
	}
	return s.origin.Handle(m)
}

// newer reports whether m is the furthest step of the exchange with B, which
// has one slot outstanding. A grant leaves once, in the order of the slots. The
// origin's answers can repeat: a late duplicate from B asks for an old one.
func (s *TransactionService) newer(m origintxn.Message) bool {
	return s.last == nil || m.Kind == origintxn.MsgGrant || m.Grant == s.last.Grant && m.Kind > s.last.Kind
}

// resend repeats the newest message to B. B has answered everything before it,
// and every role answers a repeat with its original bytes, so this is safe at
// any time and enough to end a stall.
func (s *TransactionService) resend() {
	if s.last != nil {
		_ = s.config.Carrier.Send(*s.last)
	}
}

// startBarrier runs once per transaction, at the first domain request. An
// ABORT changes nothing visible, so it needs no gate.
func (s *TransactionService) startBarrier(id record.TxnID) error {
	if s.barrier != nil && s.barrier.id == id.Request {
		return nil
	}
	p, ok := s.seq.Progress(id.Request)
	a := s.planner.active
	if !ok || a == nil || a.id != id {
		return fmt.Errorf("%w: view barrier without a prepared transaction", fsapi.Stale)
	}
	s.barrier = &transactionBarrierRun{id: id.Request}
	if !p.Commit {
		none := sha256.Sum256(append([]byte("homelabfs aborted transaction\x00"), id.Digest[:]...))
		return s.acknowledge(id.Request, func(fsapi.UUID) record.Hash { return none })
	}
	s.barrier.change, s.barrier.drained = a.change, a.reservation.Gate()
	s.barrier.stalled = true
	s.runBarrier()
	return nil
}

// runBarrier starts the barrier's goroutine unless one is running.
func (s *TransactionService) runBarrier() {
	b := s.barrier
	if b == nil || !b.stalled || s.down() {
		return
	}
	b.stalled = false
	s.wg.Go(func() { s.hold(b) })
}

// hold waits for the view's readers, then for every cache domain in turn. Only
// complete evidence acknowledges anything.
func (s *TransactionService) hold(b *transactionBarrierRun) {
	select {
	case <-b.drained:
	case <-s.ctx.Done():
	}
	if s.ctx.Err() != nil {
		return // both may have come at once
	}
	generation := s.config.View.Generation()
	evidence := map[fsapi.UUID]record.Hash{generation: sha256.Sum256(append([]byte("homelabfs readers drained\x00"), generation[:]...))}
	var err error
	for _, cache := range s.config.Caches {
		var h record.Hash
		if h, err = cache.Barrier.Hold(s.ctx, b.change.clone()); err == nil && h == (record.Hash{}) {
			err = fsapi.Unavailable
		}
		if err != nil {
			break
		}
		evidence[cache.Domain.ID] = h
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.down() {
		return
	}
	if err != nil {
		b.stalled = true
		r := s.requests[b.id]
		finish(s.status(b.id), r.waiters)
		r.waiters = nil
		return
	}
	s.planner.active.acks = s.config.View.Domains()
	if err := s.acknowledge(b.id, func(d fsapi.UUID) record.Hash { return evidence[d] }); err != nil {
		s.fail(err)
		return
	}
	s.pump()
}

func (s *TransactionService) acknowledge(id fsapi.TransactionID, evidence func(fsapi.UUID) record.Hash) error {
	domains := []fsapi.UUID{s.config.View.Generation()}
	for _, cache := range s.config.Caches {
		domains = append(domains, cache.Domain.ID)
	}
	for _, d := range domains {
		if err := s.seq.AckDomain(id, d, evidence(d)); err != nil {
			return err
		}
	}
	return nil
}

// refusedCode is the answer for a run that the Order did not take.
func refusedCode(err error) fsapi.TransactionCode {
	var refused fsapi.Errno
	if errors.As(err, &refused) || errors.Is(err, admission.ErrCapacity) {
		return fsapi.AuthorityUnavailable
	}
	return fsapi.TransactionIO
}

// Frames is A's retained chain for the view's verifier. It is read inside the view's calls,
// so under TransactionConfig.Lock.
func (s *TransactionService) Frames() record.TxnFrames { return s.seq }

// Before is origintxn.Sequencer.Before.
func (s *TransactionService) Before(certificate record.NormalRef) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.seq.Before(certificate)
}

// Forget lets the engine and this origin forget the phase slots before the one with serial below,
// on which every node of the authority has a start (origintxn.Sequencer.Forget).
func (s *TransactionService) Forget(below uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.down() {
		return nil
	}
	hash, err := record.NormalAuthorityHash(s.config.Authority)
	if err != nil {
		return err
	}
	if err := s.seq.Forget(below); err != nil {
		return err
	}
	s.origin.Forget(hash, below)
	return nil
}

// Advance goes on after the Order moved: a run got its turn or was refused.
func (s *TransactionService) Advance() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.down() {
		s.seq.Advance()
		s.pump()
	}
}

// settleRefused answers those whose run the Order refused or took back. Nothing of it was
// granted, so they are as if they had never been asked for, and may come again. Only what
// an earlier authority left stays, its sessions too, without an answer: the resumption is
// not over, and the next authority does it again.
func (s *TransactionService) settleRefused() {
	for id, waiters := range s.sessions {
		if status := s.seq.Session(id); len(waiters) > 0 && !status.Opening && !status.Open && !status.Closing && !status.Closed {
			if s.earlier[id] {
				finish(fsapi.SessionOutcome{Session: id, State: fsapi.SessionIndeterminate, Uncertainty: fsapi.MissingAuthority}, waiters)
				s.sessions[id] = nil
				continue
			}
			finish(fsapi.SessionOutcome{Session: id, State: fsapi.SessionRejected, Code: fsapi.AuthorityUnavailable}, waiters)
			delete(s.sessions, id)
		}
	}
	if !s.seq.AffinityOpen() && !s.seq.AffinityOpening() {
		s.affinity = false
	}
	for id, r := range s.open {
		if _, known := s.seq.Progress(id); known {
			continue
		}
		waiters := append(r.waiters, r.conflicts...)
		r.waiters, r.conflicts = nil, nil
		if r.recovered {
			finish(uncertain(id, fsapi.DecisionUnresolved), waiters)
			continue
		}
		finish(fsapi.TransactionOutcome{ID: id, State: fsapi.Rejected, Code: fsapi.AuthorityUnavailable}, waiters)
		delete(s.open, id)
		delete(s.requests, id)
	}
}

// settle answers sessions and requests whose state is now protected.
func (s *TransactionService) settle() {
	s.settleRefused()
	for id, waiters := range s.sessions {
		if len(waiters) > 0 && s.seq.SessionOpen(id) {
			finish(fsapi.SessionOutcome{Session: id, State: fsapi.SessionReady, RetiredThrough: s.seq.Session(id).Floor}, waiters)
			s.sessions[id] = nil
		}
	}
	for id, r := range s.requests {
		if len(r.conflicts) == 0 {
			continue
		}
		// The answer states the protected claim's digest, so it waits for it.
		if p, ok := s.seq.Progress(id); ok && p.Claimed {
			finish(fsapi.TransactionOutcome{ID: id, Claimed: true, RequestDigest: r.original.Digest(), State: fsapi.Rejected, Code: fsapi.IDConflict}, r.conflicts)
			r.conflicts = nil
		}
	}
	for id, r := range s.open {
		p, ok := s.seq.Progress(id)
		if !ok || p.Reply.Outcome == nil {
			continue
		}
		out, err := s.outcome(p.Reply)
		if err != nil {
			s.fail(err)
			return
		}
		if s.planner.Release(p.Reply.ID, out.State == fsapi.Committed); s.latched() {
			return
		}
		r.terminal = &out
		finish(out, r.waiters)
		r.waiters = nil
		delete(s.open, id)
	}
	s.settleRetirements()
	s.settleResumption()
	if s.stuck() {
		s.unsure() // what is proved got its answer above
	}
}

// stuck is no outcome: B is lost and may still have retained the last phase, so what the
// holder did stays open, and is answered as proved if the proof comes after all.
func (s *TransactionService) stuck() bool { return s.config.Stuck != nil && s.config.Stuck() != nil }

// Recheck answers whoever waits for a holder that is Stuck now. The caller asks when B's
// word was taken back, for then no message may come any more.
func (s *TransactionService) Recheck() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.down() {
		s.pump()
	}
}

// outcome translates a protected TxnResult. Every position and the decision
// record use the closure's serial as their sequence: it is the one order all
// members share, and the coordinator's cut covers its decision in it. All of
// them name the authority that protected the result, not the current one, so
// the receipt of a request is the same after every restart.
func (s *TransactionService) outcome(r origintxn.Reply) (fsapi.TransactionOutcome, error) {
	o := *r.Outcome
	out := fsapi.TransactionOutcome{ID: r.ID.Request, Claimed: true, RequestDigest: fsapi.Digest(r.ID.Digest)}
	if o.Outcome == record.TxnRejected {
		out.State, out.Code = fsapi.Rejected, fsapi.TransactionCode(o.Code)
		return out, nil
	}
	_, frame, err := chainFrame[record.TxnResult](s.seq, r.Result)
	if err != nil {
		return out, err
	}
	authority, ok := s.authorities[frame.Header.Slot.Authority]
	if !ok {
		return out, fmt.Errorf("%w: a result of an unknown authority", fsapi.Stale)
	}
	decision, err := s.decision(r, frame, authority)
	if err != nil {
		return out, err
	}
	if o.Outcome == record.TxnAborted {
		out.State, out.Code, out.AbortDecision = fsapi.Aborted, fsapi.TransactionCode(o.Code), decision
		return out, nil
	}
	result := &fsapi.CommittedResult{Object: *o.Source, Replaced: o.Replacement, Decision: *decision,
		Visibility: fsapi.Visibility{Closure: authority.Closure, Manifest: authority.ManifestVersion, Generation: o.Generation}}
	for _, cut := range o.Committed {
		position, ok := authorityPosition(authority, cut.Volume, cut.Selected.Slot.Serial)
		if !ok {
			return out, fmt.Errorf("%w: committed cut outside the closure", fsapi.Stale)
		}
		result.Positions = append(result.Positions, position)
	}
	out.State, out.Result = fsapi.Committed, result
	return out, out.Validate()
}

func (s *TransactionService) decision(r origintxn.Reply, result record.TxnResult, authority record.NormalAuthority) (*fsapi.DecisionRef, error) {
	if result.Complete == nil {
		return nil, fsapi.Stale
	}
	_, complete, err := chainFrame[record.TxnComplete](s.seq, *result.Complete)
	if err != nil {
		return nil, err
	}
	_, d, err := chainFrame[record.TxnDecision](s.seq, complete.Decision)
	if err != nil {
		return nil, err
	}
	at, ok := authorityPosition(authority, complete.Decision.Stream.Volume, d.Header.Slot.Serial)
	if !ok {
		return nil, fsapi.Stale
	}
	return &fsapi.DecisionRef{ID: fsapi.DecisionID{Coordinator: at.Volume, Generation: at.Generation, Configuration: at.Configuration, Epoch: at.Epoch, Term: d.Term, Request: r.ID.Request},
		Record: at, Digest: fsapi.Digest(complete.Decision.SHA256)}, nil
}

func authorityPosition(a record.NormalAuthority, volume fsapi.UUID, serial uint64) (fsapi.Position, bool) {
	for _, v := range a.Volumes {
		if v.Volume == volume {
			return fsapi.Position{Volume: volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, Sequence: serial}, true
		}
	}
	return fsapi.Position{}, false
}

func transactionChange(id record.TxnID, plan origintxn.Plan) TransactionChange {
	c := TransactionChange{ID: id.Request}
	for _, volume := range plan.Participants {
		redo := plan.Redo[volume]
		for _, o := range redo.Objects {
			c.Objects = append(c.Objects, o.Object)
		}
		for _, e := range redo.Entries {
			c.Names = append(c.Names, TransactionName{Parent: e.Parent, Name: e.Name})
		}
	}
	return c
}

func (c TransactionChange) clone() TransactionChange {
	c.Objects, c.Names = slices.Clone(c.Objects), slices.Clone(c.Names)
	return c
}
