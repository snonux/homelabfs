package normalnode

// The client path of a node (task 9d5, slice 1; docs/design/Core-client-io.md):
// an fsapi.Filesystem over the distributed core, on a node that is not A.
//
// A mutation becomes a REQUEST to A, runs through this node's origin and is
// answered only once the origin says Replied: O's COMMIT and result are
// durable, A retained both and A's view shows the write. By default no timer
// ends that wait. A read goes to A's committed view. Optional Sync shares
// the mutation queue and waits for A to attest the cut (client_sync.go).
//
// A caller must be able to tell three failures apart:
//
//   - Unavailable: nothing was sent, or A never granted it, or it was a read.
//     It had no effect;
//   - an errno that A's planner gave: never granted, no effect;
//   - IO for a mutation: in doubt. It was sent and may still take effect.
//
// Nothing is sent a second time. Dispatch treats a second CREATE as
// another operation. The optional DispatchNumbered retains the reply.
//
// This file admits calls and owns their lifetime; client_calls.go runs them.

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// ClientOptions configures the client path. ReadTimeout bounds a read's wait
// for A (zero: 5 s), HolderWait the wait of a mutation behind another node's
// slot (zero: slotHolderWait). Every node of a cluster has the client path, or
// none.
//
// Journal is this node's journal root. A started node needs it: the node installs
// no authority over earlier data that it finds there (CheckEarlierData).
type ClientOptions struct {
	ReadTimeout, HolderWait time.Duration
	// Barriers enables Sync for remote origins in a single install. It
	// requires the same option on A and every origin. No daemon selects it.
	Barriers bool
	// Numbered enables an in-process session for retries of one-step
	// mutations at a remote origin. No daemon enables it.
	Numbered bool
	// LabNFS reserves client dispatch for one uncached lab frontend on C.
	// All three peers must opt into numbered operations and remote Sync.
	LabNFS bool
	// LabMount reserves client dispatch for the lab export of a kernel NFS
	// client, instead of LabNFS (lab_mount.go). All three peers must have it.
	LabMount bool
	// LabRestart lets the node of a LabMount come back with its data, under
	// the A and B that run on (restart_published.go). All three peers must have it.
	LabRestart bool
	// LabTakeover lets a LabMount go on over a takeover (lab_mount_takeover.go). All three peers must have it. It needs Retirement and
	// excludes LabRestart. Transactions have it without a takeover too: the volume outlives a session with C, and so does C's mount.
	LabTakeover bool
	// LabPartner lets B serve the lab mount beside C, and A pass its clients' calls to either, so that the loss of C does not end
	// the writing at A (lab_relay.go). All three peers must have it. It needs LabTakeover.
	LabPartner bool
	// LabAgain says that this node ran before. With LabTakeover its export then opens only under a successor that names this launch.
	LabAgain bool
	// ReplyTimeout bounds an origin's wait after submitting a mutation.
	// Zero waits for the protocol or session to end.
	ReplyTimeout time.Duration
	// BoundRoomWait applies HolderWait to writes waiting for space in A's
	// journal before a grant. Runs have their own rule.
	BoundRoomWait bool
	// IsolateDispatchRetries keeps a different client's step alive while
	// an ungranted request waits for the planner or view. Without runs only.
	IsolateDispatchRetries bool
	Journal                segment.Backend
	// Space asks the disk of Journal for its free space, before this node sends a request,
	// grants one or stores a copy (write_floor.go). nil, as in most tests, asks nothing.
	Space SpaceSource
	// Checkpoints, nil by default, runs the checkpoint producer beside the
	// clients (client_checkpoint.go).
	Checkpoints *ClientCheckpoints
	// Retirement lets A's memory role release a published slot once A's own copy has
	// the origin's frames (client_release.go). It needs a running catch-up, which holds
	// the copies; without one nothing is released. On every other node its origin forgets
	// an operation once its call has the answer (Client.forget).
	Retirement bool
	// now is the clock for the age of a slot; nil is time.Now. Only tests set it.
	now func() time.Time
}

// Bounds of one node's client path. Mutations run one at a time; the rest
// waits. Beyond a bound a call is refused with Busy.
const (
	clientQueue        = 64
	clientReads        = 64
	defaultReadTimeout = 5 * time.Second
	// clientDrainWait bounds a stopping node's wait for its last write (drain).
	clientDrainWait = 5 * time.Second
)

// Client is the client path of one lifetime. The node closes it.
type Client struct {
	repl         *Replication
	carrier      *SessionCarrier // set before the first call
	view         fsapi.UUID      // the namespace view that every request names
	limit        int             // the bytes of one WRITE that A's planner takes
	timeout      time.Duration
	replyTimeout time.Duration // after Submit only
	holder       time.Duration // ClientOptions.HolderWait
	now          func() time.Time
	forgets      bool // ClientOptions.Retirement
	barriers     bool
	numbers      *requestSeries
	lab          *LabOrigin
	entry        *LabEndpoint // with lab, on every node
	mount        *LabMount    // LabMount, on every node; so is relay
	relay        *LabRelay
	restarts     bool         // ClientOptions.LabRestart
	returned     bool         // and this launch is not the node's first
	survives     bool         // ClientOptions.LabTakeover
	again        bool         // ClientOptions.LabAgain
	partner      bool         // ClientOptions.LabPartner
	open         atomic.Int32 // changes of the mount in doubt (doubts)
	barrierLimit int
	syncs        atomic.Int64  // changed by run only, one call at a time: the barriers that the origin holds
	gateWait     time.Duration // client_gate.go; zero without the snapshot gate
	until        time.Time     // run only: when the wait of its call ends
	replies      clientReplies

	ctx    context.Context
	cancel context.CancelFunc
	halted context.Context // ends with ctx or before (drain): no further mutation starts
	halt   context.CancelFunc
	idle   chan struct{} // closed once the last mutation has ended
	queue  chan clientJob
	reads  chan struct{} // one entry per running read
	done   sync.WaitGroup

	mu     sync.Mutex // guards the two below
	closed bool
	seen   *record.SelectedRef // the newest cut that A named
}

var _ fsapi.Filesystem = (*Client)(nil)

type clientCall struct {
	request *fsapi.Request
	command fsapi.Command
	doubt   *doubt     // where to note what stays in doubt, or nil
	only    fsapi.UUID // the one session on which it may begin a change, or zero (LabMount.answer)
	names   bool       // a new object has the ID of its operation (record.NormalAuthority.NamesObjects)
	row     bool       // the operation has the next ID of this node's row (operationIDs)
}

// reserved reports that only a lab export may dispatch.
func (c *Client) reserved() bool { return c.lab != nil || c.mount != nil }

// Client returns the client path, or nil when ReplicationConfig has none.
func (n *Node) Client() *Client { return n.client }

// prepareClient supplies what the client path adds to the carrier and to A's
// closure: the REQUEST planner, the replies, and the planner of a WRITE without
// a handle. Without the option c is returned as it is.
func (n *Node) prepareClient(c ReplicationConfig) (ReplicationConfig, error) {
	if c.Client == nil {
		return c, nil
	}
	if c.Client.ReplyTimeout < 0 {
		return c, fmt.Errorf("a mutation reply timeout must be nonnegative")
	}
	if c.Client.LabNFS && (!c.Client.Barriers || !c.Client.Numbered || c.Client.ReplyTimeout == 0) {
		return c, fmt.Errorf("lab NFS needs Sync, numbered requests and a bounded reply wait")
	}
	if c.Client.LabMount && (c.Client.LabNFS || c.Client.Numbered || !c.Client.Barriers || c.Client.ReplyTimeout == 0) {
		return c, fmt.Errorf("the lab mount needs Sync and a bounded reply wait, and excludes numbered requests and lab NFS")
	}
	if c.Client.LabRestart && (!c.Client.LabMount || !c.OrderedReplica) {
		return c, fmt.Errorf("a restart with data needs the lab mount and ordered launches")
	}
	if c.Client.LabTakeover && (!c.Client.LabMount || !c.Client.Retirement || c.Client.LabRestart) {
		return c, fmt.Errorf("a mount over a takeover needs the lab mount and retirement, and excludes a restart with data")
	}
	if c.Client.LabPartner && !c.Client.LabTakeover {
		return c, fmt.Errorf("a mount at the partner needs one that goes on over a takeover")
	}
	if c.Client.Numbered && c.Roles != nil && c.Roles.runs != nil {
		return c, fmt.Errorf("numbered requests need a single install without runs")
	}
	if c.Client.Numbered && (c.Client.Retirement || c.Client.Checkpoints != nil) {
		return c, fmt.Errorf("numbered requests exclude retirement and checkpoints") // a repeated number is answered from what nothing may retire
	}
	// A checks the journal of a node that comes back against its memory. Retirement moves the
	// place where that starts (return_floor.go); checkpoints alone never would.
	if c.Client.LabRestart && c.Client.Checkpoints != nil && !c.Client.Retirement {
		return c, fmt.Errorf("a restart with data beside checkpoints needs retirement")
	}
	// Beside retirement it is for the mount, whose syncs each come behind a change: the frames
	// of others would stay at A, since only a newer cut takes them.
	if c.Client.Barriers && c.Client.Checkpoints != nil && !c.Client.Retirement {
		return c, fmt.Errorf("client Sync beside checkpoints needs retirement")
	}
	if c.Roles == nil || c.Carrier == nil || c.Carrier.Planner != nil || c.Carrier.Observe != nil || c.Client.ReadTimeout < 0 || c.Client.HolderWait < 0 {
		return c, fmt.Errorf("the client path needs role state and a carrier without planner and observer")
	}
	gated := c.Checkpoints != nil && c.Checkpoints.FromCatchUp
	starts := c.Roles.runs != nil && c.Roles.runs.starts != nil // they take the place of a producer (run_snapshot.go)
	if gated && (c.Client.Checkpoints != nil || c.Client.Retirement) || c.SnapshotGate != gated && (!c.SnapshotGate || c.Client.Checkpoints == nil && !starts || !c.Client.Retirement) ||
		c.SnapshotGate && (c.Client.Numbered || c.Roles.runs != nil && !starts || c.PlanSnapshotRequests) {
		return c, fmt.Errorf("the client path beside the snapshot gate needs one producer, the gated one over the catch-up's copies or the one beside clients with retirement, or the starts of transactions, without another planner or numbers")
	}
	l := c.Roles.Limits
	k := &Client{repl: n.repl, view: c.Roles.PermissionView, limit: int(min(l.MaxSnapshotBytes, l.MaxClaimBytes/4)), timeout: cmp.Or(c.Client.ReadTimeout, defaultReadTimeout), holder: cmp.Or(c.Client.HolderWait, slotHolderWait), forgets: c.Client.Retirement,
		replyTimeout: c.Client.ReplyTimeout, replies: clientReplies{waiting: map[fsapi.UUID]*waiter{}}, queue: make(chan clientJob, clientQueue), reads: make(chan struct{}, clientReads), idle: make(chan struct{})}
	if k.now = c.Client.now; k.now == nil {
		k.now = time.Now
	}
	if c.SnapshotGate {
		k.gateWait = clientGateWait
	}
	if c.Client.Numbered {
		k.numbers = &requestSeries{}
	}
	if c.Client.LabNFS {
		k.lab, k.entry = &LabOrigin{client: k}, &LabEndpoint{client: k}
	}
	k.barrierLimit = maxClientBarriers
	if c.Client.LabMount {
		k.mount, k.relay = &LabMount{client: k, handles: map[fsapi.OpenHandle]mountHandle{}}, &LabRelay{client: k}
		k.survives, k.again, k.partner, k.barrierLimit = c.Client.LabTakeover, c.Client.LabAgain, c.Client.LabPartner, maxMountBarriers(l)
		if k.forgets {
			k.barrierLimit += syncsBehind // keptSyncs
		}
		if k.restarts = c.Client.LabRestart; k.restarts && n.lifetime != nil {
			_, k.returned = n.lifetime.Previous()
		}
	}
	k.ctx, k.cancel = context.WithCancel(context.Background())
	k.halted, k.halt = context.WithCancel(k.ctx)
	if k.mount != nil {
		k.mount.quit, k.mount.quits = context.WithCancel(k.ctx)
	}
	roles := *c.Roles
	k.barriers, roles.barriers, roles.barrierLimit = c.Client.Barriers, c.Client.Barriers, k.barrierLimit
	if k.partner {
		roles.barrierLimit += syncsBehind // of a second origin (keptSyncs)
	}
	if k.survives {
		roles.barrierLimit += syncsBehind // of a fourth node, which only such a mount has
	}
	if k.barriers {
		n.repl.auth.AdmitClientBarriers()
	}
	if k.reserved() {
		err := n.repl.auth.AdmitLabFrontend()
		if err == nil && k.survives {
			err = n.repl.auth.AdmitLabTakeover()
		}
		if err == nil && k.partner {
			err = n.repl.auth.AdmitLabPartner()
		}
		if err != nil {
			k.halt()
			k.cancel()
			return c, err
		}
	}
	roles.boundRoomWait, roles.holderWait = c.Client.BoundRoomWait, k.holder
	roles.isolateRetries = c.Client.IsolateDispatchRetries
	roles.room = newDiskRoom(c.Client.Space, l)
	roles.planner = func(p *fsservice.LogicalPlanner) sequencer.Planner { return clientWrites{p, roles.room} }
	if c.Client.Retirement {
		roles.holds = n.holds
		if c.Client.LabRestart {
			roles.floors, roles.copyEnd = true, n.copyEnd
		}
	}
	c.Roles, c.Carrier = &roles, &CarrierOptions{Planner: k.plan, Observe: k.replies.observe}
	n.client = k
	return c, nil
}

// startClient starts the prepared client path. It closes before the carrier.
func (n *Node) startClient() {
	k := n.client
	if k == nil {
		return
	}
	k.carrier = n.carrier
	k.carrier.limit = k.holder
	if k.reserved() {
		k.startLab()
	}
	n.repl.mu.Lock()
	n.repl.clients = true // A serves the other origins without B
	n.repl.client = k
	n.repl.mu.Unlock()
	n.repl.OnSessionClose(k.replies.ended)
	n.services = append(n.services, k)
	k.done.Go(k.run)
	k.done.Go(k.watchHolder)
}

// watchHolder checks the age of an open slot and, with BoundRoomWait,
// of a request waiting for journal room on A.
func (c *Client) watchHolder() { c.repl.watchHolder(c.ctx, c.now, c.holder) }

// drain ends this node's writes while it still has its sessions, so that a node
// that stops leaves no open slot behind. No call is admitted any more, those that
// wait end as not done, and the one that was sent is cancelled unless it is
// committed; then it is let finish. After clientDrainWait, or without a session
// with A, the node stops all the same, as if it were killed.
func (c *Client) drain() {
	c.stopAdmission()
	c.repl.drainOrigin(c.idle)
}

// drainOrigin is drain once nobody new submits: idle is closed when the last submitter is
// done. The snapshot planner has no Client, and calls it alone. Nothing stops submissions
// there: whoever adds a writer to that path must stop it first.
func (r *Replication) drainOrigin(idle <-chan struct{}) {
	for end := time.Now().Add(clientDrainWait); time.Now().Before(end); time.Sleep(drainPoll) {
		o, err := r.Origin()
		if err != nil {
			return
		}
		// Asked again each time: a call may still be on its way to Submit.
		left, err := o.Drain(context.Background())
		if errors.Is(err, origin.ErrBlocked) {
			return
		}
		select {
		case <-idle:
			if left == 0 {
				return
			}
		default:
		}
	}
}

// stopAdmission leaves the origin and carrier running. Only they can
// resolve an outstanding operation after the caller has stopped waiting.
func (c *Client) stopAdmission() {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	c.halt()
}

// Close completes every call: a mutation that was sent and has no outcome with
// IO, everything else with Unavailable.
func (c *Client) Close() error {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	c.cancel()
	c.done.Wait()
	return nil
}

// Root returns the root directory of the volume under the installed authority.
func (c *Client) Root() (fsapi.ObjectID, error) {
	a, hash, err := c.repl.clientAuthority()
	if err != nil {
		return fsapi.ObjectID{}, fmt.Errorf("%w: %w", fsapi.Unavailable, err)
	}
	return c.repl.roles.rootOf(a, hash), nil
}

// RecoveryGeneration is that of the installed authority. It holds as long as the
// daemon runs: a takeover keeps it, the promise store of a node with takeovers
// takes no other, and a rollback starts new daemons.
func (c *Client) RecoveryGeneration() (fsapi.UUID, error) {
	a, _, err := c.repl.clientAuthority()
	if err != nil {
		return fsapi.UUID{}, fmt.Errorf("%w: %w", fsapi.Unavailable, err)
	}
	if !a.RecoveryGeneration.Valid() {
		return fsapi.UUID{}, fmt.Errorf("%w: an authority without a recovery generation", fsapi.Invalid)
	}
	return a.RecoveryGeneration, nil
}

// authorityID is an ID that every node derives from the installed authority.
func authorityID(hash record.Hash, purpose string) (id fsapi.UUID) {
	h := sha256.New()
	_, _ = h.Write([]byte("HOMELABFS-CLIENT-" + purpose + "\x00"))
	_, _ = h.Write(hash[:])
	copy(id[:], h.Sum(nil))
	return id
}

// clientAuthority returns the installed authority and its hash. The client
// path serves exactly one volume. Nobody changes an authority's sets.
func (r *Replication) clientAuthority() (record.NormalAuthority, record.Hash, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.authority == nil || len(r.authority.Volumes) != 1 {
		return record.NormalAuthority{}, record.Hash{}, fmt.Errorf("%w: no installed authority over one volume", ErrNotReady)
	}
	return *r.authority, r.hash, nil
}

// Dispatch admits CREATE (exclusive, without a handle), MKDIR, SYMLINK, LINK,
// UNLINK, RMDIR, RENAME, WRITE, TRUNCATE, SETATTR (with explicit times), LOOKUP
// (without a reference), GETATTR, READ, READDIR and READLINK by object ID. Everything
// else except optional Sync is Unsupported, as is every call on A.
// Cancelling ctx later changes nothing.
func (c *Client) Dispatch(ctx context.Context, r *fsapi.Request, command fsapi.Command) error {
	if c.reserved() {
		return fsapi.Unsupported
	}
	return c.dispatch(ctx, r, command, record.RequestID{})
}

func (c *Client) dispatch(ctx context.Context, r *fsapi.Request, command fsapi.Command, id record.RequestID) error {
	return c.admit(ctx, r, command, clientJob{id: id})
}

// admit queues job for r and command, or begins the read that command is.
func (c *Client) admit(ctx context.Context, r *fsapi.Request, command fsapi.Command, job clientJob) error {
	if err := errors.Join(r.Validate(), ctx.Err()); err != nil {
		return err
	}
	read, err := c.gated(command)
	if err != nil {
		return err
	}
	if job.id.Valid() && (read || command.Operation == fsapi.Sync || finds(command.Operation)) {
		return fsapi.Unsupported
	}
	call := clientCall{request: r, command: command.Clone(), doubt: job.doubt, only: job.only}
	job.clientCall = call
	c.mu.Lock() // orders the call before Close
	defer c.mu.Unlock()
	if c.closed {
		return fsapi.Unavailable
	}
	if !read {
		job.until = time.Now().Add(c.gateWait)
		select {
		case c.queue <- job:
			return nil
		default:
			full := fsapi.Busy
			if c.gateWait > 0 { // the gate may hold them all: try again later
				full = fsapi.Unavailable
			}
			return fmt.Errorf("normalnode: %d mutations wait: %w", clientQueue, full)
		}
	}
	select {
	case c.reads <- struct{}{}:
	default:
		return fmt.Errorf("normalnode: %d reads wait: %w", clientReads, fsapi.Busy)
	}
	c.done.Go(func() {
		defer func() { <-c.reads }()
		c.finishGated(call, c.read(call), true)
	})
	return nil
}

// admits checks what can be known before anything is sent, and reports whether
// command is a read.
func (c *Client) admits(command fsapi.Command) (read bool, err error) {
	switch command.Operation {
	case fsapi.Sync:
		if !c.barriers {
			return false, fsapi.Unsupported
		}
		if err := checkSync(command); err != nil {
			return false, err
		}
	case fsapi.Lookup:
		if !command.Unreferenced {
			return false, fmt.Errorf("normalnode: LOOKUP gives no reference here: %w", fsapi.Unsupported)
		}
		read = true
	case fsapi.Getattr, fsapi.Read, fsapi.Readlink, fsapi.Readdir:
		read = true
	case fsapi.Create, fsapi.Mkdir, fsapi.SymlinkOp, fsapi.LinkOp, fsapi.Unlink, fsapi.Rmdir, fsapi.RenameOp, fsapi.Write, fsapi.Truncate, fsapi.Setattr:
		if _, err := intentOf(command, fsapi.ObjectID{}, nil); err != nil {
			return false, err
		}
		if len(command.Data) > c.limit {
			return false, fmt.Errorf("normalnode: at most %d bytes per WRITE: %w", c.limit, fsapi.Invalid)
		}
	default:
		return false, fmt.Errorf("normalnode: operation %d is not served by the client path: %w", command.Operation, fsapi.Unsupported)
	}
	a, _, err := c.repl.clientAuthority()
	switch {
	case err != nil:
		return read, fmt.Errorf("%w: %w", fsapi.Unavailable, err)
	case a.Sequencer.Node == c.repl.local.Node:
		return read, fmt.Errorf("normalnode: A takes no client calls yet (O = A): %w", fsapi.Unsupported)
	case command.Mount != a.Volumes[0].Volume:
		return read, fmt.Errorf("normalnode: another volume: %w", fsapi.Invalid)
	}
	if err := c.repl.Ready(); err != nil {
		return read, fmt.Errorf("%w: %w", fsapi.Unavailable, err)
	}
	return read, nil
}

// run executes the mutations one by one. After drain or Close it sends no more
// and refuses those that still wait.
func (c *Client) run() {
	defer close(c.idle)
	for c.halted.Err() == nil {
		select {
		case job := <-c.queue:
			call := job.clientCall
			if c.halted.Err() != nil {
				c.finishStopped(job)
				continue
			}
			c.until = job.until
			result := c.executeJob(job)
			c.finishGated(call, result, false)
			c.forget() // behind it: a change that this node may not answer for any more is in doubt from there on (doubts), and is kept
		case <-c.halted.Done():
		}
	}
	for len(c.queue) > 0 { // closed, so nothing is added any more
		c.finishStopped(<-c.queue)
	}
}

// forget lets the origin drop what is over (origin.ForgetAnswered), with the key alone. Only run
// may call it, between two mutations: there no call is left that asks for an operation's state. One
// that ended in doubt is dropped after a later mutation, once it is over.
func (c *Client) forget() {
	if !c.forgets {
		return
	}
	if o, err := c.repl.Origin(); err == nil {
		if c.open.Load() == 0 { // else what became of one of them would be forgotten too
			o.ForgetAnswered()
		}
		c.syncs.Store(int64(o.ForgetBarriers()))
	}
}

// finish completes a request. A result that fsapi refuses is reported as IO:
// the request must complete, and never with a success that was not checked.
func finish(r *fsapi.Request, result fsapi.Result) {
	if r.Completion().Complete(result) != nil {
		_ = r.Completion().Complete(fsapi.Result{Code: fsapi.IO})
	}
}

// saw notes a cut that A named. A's later answers may not be older (newest).
func (c *Client) saw(cut record.SelectedRef) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.seen == nil || c.seen.Slot.Authority != cut.Slot.Authority || c.seen.Slot.Serial < cut.Slot.Serial {
		c.seen = &cut
	}
}

// newest returns the newest cut seen under authority, or nil.
func (c *Client) newest(authority record.Hash) *record.SelectedRef {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.seen == nil || c.seen.Slot.Authority != authority {
		return nil
	}
	cut := *c.seen
	return &cut
}
