package normalnode

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"sync/atomic"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/replication/memory"
	"git.buetow.org/homelabfs/internal/replication/orderwire"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/replication/verify"
	"git.buetow.org/homelabfs/internal/storage"
)

// This file is the daemon's roles with the one order (r15 slice 4d-4b;
// docs/spec/Transactions/06-one-order-joining.md): A's Machine with runs, its gate, its
// journal as the reader and the stop of certificates, B's kept roles, and an End on both.
// RoleConfig.runs switches all of it on, and nothing but a test sets that.

// orderCarrier is what the one order needs of the Carrier. SessionCarrier has it.
type orderCarrier interface {
	SendPhase(context.Context, origintxn.Message) error
	CertificatesAhead(context.Context, record.Launch) error
	TellOrder()
}

// orderParts is what the roles share with the Replication: the End that its carrier asks
// for, and what the trims of its journals leave for B. It takes no lock that waits, for the
// carrier asks under A's stream lock.
type orderParts struct {
	repl         *Replication
	end          atomic.Pointer[orderwire.End]
	certificates CertificateStop
	unwatch      context.CancelFunc // of watchMemory, under roleState.mu
}

// closureRuns is what a closure has beside its Machine if runs are on, else nil.
type closureRuns struct {
	partner record.Launch
	carrier orderCarrier
	service *fsservice.TransactionService
	end     *orderwire.End
	order   *memory.OneOrder // of A as M
	unpin   func()
	stopOwn func()                // stops A's own origin once the sequencer's right is gone (roleState.stopOwnOrigin)
	sweep   func()                // closure.checkHolder, once a right of the service is stopped (watchRights)
	failed  atomic.Pointer[error] // of the last sweep, for RestartWait (swept)
	steps   uint64                // of the Machine, under the stream lock
	gate    *RunGate
	limits  storage.Limits                                                             // of the captured baseline
	held    func(context.Context, record.TxnID, logicalview.Domain, record.Hash) error // runsConfig.held
	looked  func() error                                                               // Replication.everyNodeLooked, until it was nil once
	unasked atomic.Pointer[error]
	shut    func() bool           // the etcd gate is not open for the authority
	off     atomic.Pointer[error] // Machine.RunsOff at the last look, for the status (notesOff)
	rights  []*fence.Participant  // SequencerGate and OriginChoice, or none (takeGate)
	unwatch context.CancelFunc    // of watchRights
	later   func() bool           // a full view will soon have room (roomBelowStarts), or nil
	stopAt  func() uint64         // RunGateConfig.StopAt, or nil
}

var _ record.TxnFrames = (*closureRuns)(nil)

// Frame and ResultAcceptance are the service's chain, which is built after the verifier.
func (r *closureRuns) Frame(ref record.NormalRef) ([]byte, bool) {
	if r.service == nil {
		return nil, false
	}
	return r.service.Frames().Frame(ref)
}

func (r *closureRuns) ResultAcceptance(grant record.NormalRef) (record.NormalRef, bool) {
	if r.service == nil {
		return record.NormalRef{}, false
	}
	return r.service.Frames().ResultAcceptance(grant)
}

// Send implements fsservice.TransactionCarrier. The End sends what is lost here again on
// the next session, and the carrier ends the one that lost it.
func (r *closureRuns) Send(m origintxn.Message) error {
	return r.carrier.SendPhase(context.Background(), m)
}

// look asks for the other nodes' disks before the first run, where no lock is held. What
// they said once stays said.
func (r *closureRuns) look() {
	if r.unasked.Load() == nil {
		return
	}
	if err := r.looked(); err != nil {
		r.unasked.Store(&err)
		return
	}
	r.unasked.Store(nil)
}

// firstWait is what look found, for the gate, which holds the stream lock.
func (r *closureRuns) firstWait() error {
	if err := r.unasked.Load(); err != nil {
		return *err
	}
	return nil
}

// takesNoWrite reports that A refuses each new write at its door (refuseFirst, refuseGated), so none waits behind a successor's
// first run.
func (r *closureRuns) takesNoWrite() bool { return r.firstWait() != nil || r.shut() }

// notesOff keeps for the status why no transaction begins any more under this authority. The caller has the stream lock.
func (r *closureRuns) notesOff(err error) {
	if r != nil && err != nil {
		r.off.Store(&err)
	}
}

// verifies is what the closure's verifier needs to know phase slots, or nil.
func (r *closureRuns) verifies() *verify.Transactions {
	if r == nil {
		return nil
	}
	return &verify.Transactions{Frames: r, Runs: true, Domain: r.held}
}

// stepped notes a step of the Machine that did something.
func (r *closureRuns) stepped() {
	if r != nil {
		r.steps++
	}
}

// close ends the gate and the service, whose waiters hear INDETERMINATE. It takes the stream
// lock. The caller has the Replication's lock too, so it waits for no cache domain: not
// for one that is silent in its barrier although its context has ended (B1), and not for
// one that is silent in Clean, where a transaction waits with the stream lock (B2). The
// gate goes first for that.
func (r *closureRuns) close() {
	if r == nil {
		return
	}
	if r.unwatch != nil {
		r.unwatch()
	}
	if r.gate != nil {
		r.gate.Close()
	}
	if r.service != nil {
		r.service.End()
	}
}

// restartWait is the status of a node whose view stays reserved for a transaction
// (docs/spec/Transactions/07-one-order-visible-cuts.md, item 5). An install, or a stop of
// the role, ended the service while the transaction had the view. Nobody in this process
// can finish it: the service is gone, and a new one would need a new view beside this one,
// which A never builds (errHeld). So no later install of this process makes the node A
// again, under whatever authority, and no reader, domain or retirement that goes changes
// that (TestAnInstallEndsTheServiceInItsBarrier). Only a new start does: its RAM is empty,
// and a new authority recovers the transaction from the disks. It is an errHeld.
type restartWait struct {
	authority record.Hash
	id        record.TxnID
	commit    bool
}

// notIfItStays stands before the advice to start a stopped A again. A change that keeps this A (docs/spec/Takeover/23-a-new-partner.md) ends such
// a wait, and a new start would end that change, with the volume closed.
const notIfItStays = "If takeover-start --owner-stays is under way here, follow its status and start nothing again: it ends this, and it needs this process. Else: "

func (w *restartWait) Error() string {
	decided := "this process was not told whether its COMMIT is decided; the disks say it"
	if w.commit {
		decided = "its COMMIT is decided, so it must be finished and may have been seen"
	}
	return fmt.Sprintf("WAITING(restart): A's view of authority %x stays reserved for transaction %d of session %v, whose service ended in an install, a stop of the role or a takeover; %s. "+
		"Nobody in this process can finish it, so no later install here makes this node A again, under no authority, and this never ends by itself. "+
		notIfItStays+"Start the node again: a new authority then recovers the transaction from the disks. The node may still be B or C",
		w.authority[:6], w.id.Request.Number, w.id.Request.Session.Nonce, decided)
}

func (w *restartWait) Unwrap() error { return errHeld }

// reserved is the restartWait of a released closure of authority, or nil if no transaction
// has its view. It takes the stream lock.
func (r *closureRuns) reserved(authority record.Hash) *restartWait {
	if r == nil || r.service == nil {
		return nil
	}
	id, commit, ok := r.service.Reserved()
	if !ok {
		return nil
	}
	return &restartWait{authority: authority, id: id, commit: commit}
}

// RestartWait reports that this process can never be A again, because the view of a
// released closure stays reserved for a transaction, or that A stands still under this
// authority behind an own slot that nobody here can end (ownWait), or that the sweep of the
// stopped A failed (sweepWait), or nil. The install that is refused
// for it says the same. It holds no lock while it asks the roles, and they take theirs alone.
func (r *Replication) RestartWait() error {
	r.mu.Lock()
	roles, hash := r.roles, r.hash
	r.mu.Unlock()
	if roles == nil {
		return nil
	}
	if w := roles.stoppedWait(hash); w != nil {
		return w
	}
	var wait *restartWait
	if errors.As(roles.heldErr(), &wait) {
		return wait
	}
	if w := roles.ownWait(hash); w != nil { // an own slot of A that nobody here can end
		return w
	}
	return roles.sweepWait(hash) // K3: behind the named waits, which say more
}

// swept notes how the sweep of a stopped A ended (K3 of the review of slice 3b). At an A
// without the client path no look by the clock follows the sweep, so nobody would hear its
// error: it is kept until a sweep ends well, and RestartWait tells it (sweepWait).
func (r *closureRuns) swept(err error) {
	if err == nil {
		r.failed.Store(nil)
		return
	}
	r.failed.Store(&err)
}

// sweepWait is the error of the last sweep of the installed closure's stopped A, or nil.
func (s *roleState) sweepWait(authority record.Hash) error {
	s.mu.Lock()
	c := s.closure
	s.mu.Unlock()
	if c == nil || c.hash != authority || c.runs == nil {
		return nil
	}
	if err := c.runs.failed.Load(); err != nil {
		return fmt.Errorf("WAITING(sequencer-gate): the sweep of the stopped A failed, so what waited there without a grant may wait on: %w: %w", *err, fsapi.Unavailable)
	}
	return nil
}

// leaves gives back the room on the disk that a run of this closure holds. The caller has the stream lock, and the Machine is abandoned.
func (r *closureRuns) leaves() {
	if r != nil && r.gate != nil {
		r.gate.Leave(origintxn.RunRequest{})
	}
}

// letTrim lets the trim go on: a Machine that is gone asks for no certificate. The caller
// holds the stream lock, behind the fence.
func (r *closureRuns) letTrim() {
	if r != nil && r.unpin != nil {
		r.unpin()
	}
}

// streamLock is A's stream lock for the engine and what stands over it. Who has it is the
// holder of the stream, as inside Sequence, and only context names it, which nobody but the
// service's part of the Machine gets (sequencer.Held). So the Ledger refuses a phase frame
// that comes from anywhere else, also while another call or the service has the stream.
//
// It takes the rights of A too, once it has the lock, and gives them back behind it. Without
// one of them it names no holder, so the Ledger refuses each phase frame, and stopped tells the
// service why (serving_runs.go).
type streamLock struct {
	s      *SerialStream
	rights []*fence.Participant
	token  atomic.Pointer[holderToken]
	leave  func() // under the lock, as why
	why    error
}

func (l *streamLock) Lock() {
	l.s.mu.Lock()
	if l.leave, l.why = admitAll(l.rights); l.why != nil {
		return
	}
	token := new(holderToken)
	l.s.setHolder(token)
	l.token.Store(token)
}

func (l *streamLock) Unlock() {
	l.token.Store(nil)
	l.s.setHolder(nil)
	leave := l.leave
	l.s.mu.Unlock()
	leave()
}

// stopped is fsservice.TransactionConfig.Stopped. The caller has the lock.
func (l *streamLock) stopped() error { return l.why }

func (l *streamLock) context() context.Context {
	return context.WithValue(context.Background(), holderKey{}, l.token.Load())
}

// runNetwork notes what B lacks where an ordinary grant is given out whose M is B, before
// the grant or its fragment can leave (orderwire.End.Opened).
type runNetwork struct {
	*PublishedLog
	runs *closureRuns
}

func (n runNetwork) Grant(ctx context.Context, to record.Launch, frame []byte) error {
	r, err := record.DecodeNormal(frame)
	if err != nil {
		return err
	}
	if g, ok := r.Payload.(record.NormalGrant); ok && g.Recipient == n.runs.partner {
		ref, err := record.NormalReference(frame)
		if err != nil {
			return err
		}
		n.runs.end.Opened(ref)
	}
	return n.PublishedLog.Grant(ctx, to, frame)
}

// ownSource is the open journal below a role's source.
func ownSource(f *fencedSource) (*segment.OriginSource, error) {
	switch j := f.source.(type) {
	case *SharedJournal:
		return j.OriginSource, nil
	case *segment.OriginSource:
		return j, nil
	}
	return nil, fmt.Errorf("normalnode: runs over a journal that is no segment journal: %w", fsapi.Unsupported)
}

// reserve turns on the reserve of A's stream for runs or a gated producer
// using catch-up. A repeated install must preserve spent room. Trimming
// has its own peer updates, absent on the gated path.
func (s *roleState) reserve(ctx context.Context, a record.NormalAuthority, c *closure) error {
	src, err := ownSource(c.source)
	if err != nil || !s.cfg.reserveSnapshots && src.Reserve().Withheld > 0 {
		return err
	}
	err = c.serial.Sequence(ctx, func(ctx context.Context) error {
		peers := peersOf(a, s.local.Node)
		if s.cfg.reserveSnapshots && src.Reserve().Withheld > 0 {
			src.ExpectPeers(peers)
			return nil
		}
		return src.ReserveRelease(ctx, peers)
	})
	if err != nil {
		if s.cfg.reserveSnapshots {
			return fmt.Errorf("normalnode: reserve A's snapshot journal: %w", err)
		}
		return fmt.Errorf("normalnode: runs need the reserve of A's journal, which only one that rolls has (SharedJournals): %w", err)
	}
	return nil
}

// machineWithRuns builds A's Machine, its gate and the service over both.
func (s *roleState) machineWithRuns(a record.NormalAuthority, c *closure, m sequencer.Config) error {
	if s.cfg.room == nil {
		return fmt.Errorf("normalnode: runs without the room of A's disk, which the client path with its free space has: %w", fsapi.Unsupported)
	}
	if s.order.repl.snapshot != nil {
		return fmt.Errorf("normalnode: runs beside the snapshot barrier, which does not wait for a transaction: %w", fsapi.Unsupported)
	}
	begins, err := s.beginning(a)
	if err != nil {
		return err
	}
	src, err := ownSource(c.source)
	if err != nil {
		return err
	}
	stream, r := c.serial.Stream(), c.runs
	stop, unpin := s.order.certificates.Stop(func(record.UUID) record.OriginStream { return stream }) // one volume (build)
	r.unpin = unpin
	if m.Network, err = s.syncsOver(c, runNetwork{c.published, r}); err != nil {
		return err
	}
	lock := &streamLock{s: c.serial, rights: r.rights}
	c.machine, err = sequencer.NewWithRuns(context.Background(), m, sequencer.RunInputs{Stop: stop, Now: s.cfg.runs.now, Base: begins.base,
		Certificates: JournalCertificates{Journal: func(of record.OriginStream) *segment.OriginSource {
			if of != stream {
				return nil
			}
			return src
		}}}, func(machine *sequencer.Machine) error {
		gate, err := NewRunGate(RunGateConfig{View: c.view, Machine: machine, Domains: s.cfg.runs.gates(), FirstWait: r.firstWait, Limits: s.cfg.Limits})
		if err != nil {
			return err
		}
		gate.disk, r.gate = s.cfg.room, gate // the room that everything else that writes asks too
		gate.c.CleanLimit, gate.c.Later, gate.c.PhaseBytes = s.cfg.runs.cleanLimit, r.later, cmp.Or(s.cfg.runs.phases, phaseMemory)
		gate.c.StopAt = r.stopAt
		if r.order, err = memory.NewOneOrder(s.local, a, m.Baseline, machine.Last); err != nil {
			return err
		}
		held := machine.HeldBy(lock.context)
		r.service, err = s.chain(a, src, fsservice.TransactionConfig{View: c.view, Authority: a, Baseline: m.Baseline, Carrier: r,
			Journals: func(node, _ record.UUID) record.OriginStream { return originStream(a, node, s.cfg.Journal) },
			Caches:   s.cfg.runs.caches(), StorageLimits: r.limits,
			Views: []fsservice.TransactionView{{ID: s.cfg.PermissionView, Volume: stream.Volume}},
			Cuts:  c.published, // the one cut of each transaction (part 7 of the transactions)
			Order: held, Room: gate, Place: held.PlaceFrame, Lock: lock, Stuck: machine.Stuck, Stopped: lock.stopped}, begins)
		return err
	})
	if err != nil {
		return err
	}
	r.end, err = orderwire.New(orderwire.Config{Self: s.local, Authority: a, Machine: c.machine,
		Locked:  c.lockedOrder,
		Deliver: c.deliverPhase,
		Frame:   c.frames.Frame,
		// What came of the reader's error is asked again with the next part that is due.
		Said: func(ctx context.Context, _ error) { r.service.Recheck(); c.drive(ctx) }})
	if err == nil {
		r.watchRights()
	}
	return err
}

// deliverPhase takes B's answer about a phase slot. An error ends the session with B, so
// only a message that no node sends which keeps the protocol gives one. A service that has
// failed says so in Err, and what it refuses besides is late or came twice.
func (c *closure) deliverPhase(ctx context.Context, m origintxn.Message) error {
	err := c.runs.service.Deliver(m)
	c.drive(ctx)
	if errors.Is(err, origintxn.ErrRole) {
		return err
	}
	return nil
}

// sequence is serial.Sequence for a step after which a run may go on.
func (c *closure) sequence(ctx context.Context, step func(context.Context) error) error {
	err := c.serial.Sequence(ctx, step)
	c.drive(ctx)
	return err
}

// drive moves the engine and the Machine in turns until neither goes on, and then gives B
// what is due. The caller holds no lock. Without runs it does nothing. An error is that of
// one message or one plan, which the next step repeats (watchHolder).
func (c *closure) drive(ctx context.Context) {
	if c.runs == nil {
		return
	}
	c.runs.look()
	for range 64 {
		c.runs.service.Advance()
		moved := false
		if err := c.serial.Sequence(ctx, func(ctx context.Context) error {
			before := c.runs.steps
			_, err := c.pump(ctx, record.UUID{})
			moved = c.runs.steps != before
			return err
		}); err != nil || !moved {
			break
		}
	}
	_ = c.runs.carrier.CertificatesAhead(ctx, c.runs.partner) // a failed send ends the session, and a read is tried again
}

// joinOrder gives the carrier this node's End under the authority that was just installed,
// on A the one of its closure. B's roles are those that this process has for the authority;
// a second install changes how they tell A. Other nodes have no End, for A's gate refuses
// their work.
func (s *roleState) joinOrder(ctx context.Context, a record.NormalAuthority, hash record.Hash) error {
	if s.cfg.runs == nil {
		return nil
	}
	switch s.local {
	case a.Sequencer:
		c, err := s.closureFor(hash)
		if err != nil {
			return err
		}
		s.order.end.Store(c.runs.end)
	case a.OwnerPartner:
		right, err := s.stopOfMemory(hash) // first: without its right no role is made, and none is kept
		if err != nil {
			return err
		}
		_, _, baseline, err := s.baseline(ctx, a)
		if err != nil {
			return err
		}
		p, err := s.partners.For(memory.Config{Self: s.local, Authority: a, Baseline: baseline, Limits: s.memoryLimits()}, rand.Reader, s.cfg.Carrier.(orderCarrier).TellOrder)
		if err != nil {
			return err
		}
		p.releases(s.cfg.holds)
		end, err := orderwire.New(orderwire.Config{Self: s.local, Authority: a, Partner: p.Partner, Locked: p.Locked, Right: s.memoryRight(hash), Deliver: func(_ context.Context, m origintxn.Message) error {
			return fmt.Errorf("normalnode: a phase message for no role of B: %w", origintxn.ErrRole)
		}})
		if err != nil {
			return err
		}
		s.order.end.Store(end)
		s.watchMemory(right, p)
	}
	return nil
}
