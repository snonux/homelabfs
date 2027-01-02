package normalnode

// The lab export for a kernel NFS client (ClientOptions.LabMount). C's NFS
// server runs over LabMount, and A's passes whole calls to it (LabRelay). So C
// is still the only origin, but there is no gate over a whole RPC and no
// receipt: a kernel client gives none.
//
// Nothing here or in the NFS server answers a read from a cache. Every read
// goes to A's committed view while its call runs, so an answer that reaches
// the client late is one of a read beside the later write, not of one after it.
// What the client's own page cache shows is outside the guarantee
// (docs/NFS-guest-path.md, "Cache domain rule"). FUSE mounts still need G-08.

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
)

// maxMountBarriers lets every change that A's view has room for have its
// barrier, also in a view with more room than usual. Neither side forgets one
// within an install, unless the view retires (keptSyncs).
func maxMountBarriers(l logicalview.Limits) int { return max(64, l.Claims) }

// syncsBehind is the room for syncs of changes that stand before the oldest held one and are
// retired (keptSyncs): a full queue, the change under way, and as many again for callers that
// come between LabMount.sync's look at the changes and its place in the queue.
const syncsBehind = 2 * clientQueue

// maxMountHandles bounds the open handles; the NFS server has one for each
// READ or WRITE that runs.
const maxMountHandles = 256

// LabMount is an fsapi.Filesystem on C for an NFS server without a kernel
// mount of its own. It adds to the client path what that server needs: open
// handles, which live in memory and name an object, references, which hold
// nothing, creation of a file that may exist, times of "now", and Sync.
//
// A change whose outcome is in doubt, or whose barrier failed, ends it and the
// session with A for good, and the lab run with it. With ClientOptions.LabTakeover it waits instead
// (lab_mount_takeover.go).
type LabMount struct {
	client *Client
	header record.ControlHeader // A to C, fixed by bind
	server atomic.Pointer[func(ctx context.Context, record []byte) []byte]
	quit   context.Context // Quit ends it
	quits  context.CancelFunc

	mu      sync.Mutex
	bound   bool
	failed  bool
	next    fsapi.OpenHandle
	handles map[fsapi.OpenHandle]mountHandle
	barrier sync.Mutex // one barrier at a time; taken before mu
	running int        // changes that have no outcome yet
	changes uint64     // changes that had an effect
	covered uint64     // of those, how many a finished barrier covers
}

type mountHandle struct {
	object fsapi.ObjectID
	access fsapi.AccessMode
}

var _ fsapi.Filesystem = (*LabMount)(nil)

// LabMount returns C's filesystem for the lab mount and binds it to the first
// READY session with A. The first call also makes the volume's first change,
// the mode of the root: before a publication no read has an answer, so nobody
// could mount. It is Unsupported on A and B, ErrNotFirstLaunch on a fourth node that serves nobody under this authority, and Unavailable until A grants
// that change. A launch that returned only reads the root. Either call tells A
// that C takes records now (labRoute.heard).
func (c *Client) LabMount(ctx context.Context) (*LabMount, error) {
	if c == nil || c.mount == nil {
		return nil, fsapi.Unsupported
	}
	a, hash, err := c.repl.clientAuthority()
	if err == nil {
		err = c.mountsHere(a, hash)
	}
	if err != nil {
		return nil, err
	}
	m := c.mount
	m.mu.Lock()
	if m.failed {
		m.mu.Unlock()
		return nil, fsapi.Stale
	}
	if !m.bound && !c.survives {
		h, err := c.labHeader()
		if err != nil {
			m.mu.Unlock()
			return nil, err
		}
		m.header, m.bound = h, true
	}
	first := m.changes == 0
	m.mu.Unlock()
	if !first {
		return m, nil
	}
	root, err := c.Root()
	if err != nil {
		return nil, err
	}
	// The volume has a history, and its root perhaps another mode. B and a fourth node wait for that of C: if two set it, the second could undo a client's.
	if third, ok := labC(a); c.returned || c.survives && record.TakenOver(a) || !ok || third != c.repl.local.Node {
		if r := m.run(ctx, fsapi.Cred{}, fsapi.Command{Operation: fsapi.Getattr, Mount: root.Home, Object: root}); r.Code != fsapi.OK {
			return nil, r.Code
		}
		return m, nil
	}
	mode := uint16(0o755)
	if k := c.repl.roles.succeeds(hash); k != nil { // a rollback: the root has its mode already, and still nobody can read before a change
		if mode, err = k.rootMode(); err != nil {
			return nil, err
		}
	}
	q := fsapi.Command{Operation: fsapi.Setattr, Mount: root.Home, Object: root, Attributes: fsapi.Attributes{Mode: &mode}}
	if r := m.call(ctx, fsapi.Cred{}, q); r.Code != fsapi.OK {
		return nil, r.Code
	}
	return m, nil
}

// Serve gives the NFS server that answers what A passes on.
func (m *LabMount) Serve(server func(ctx context.Context, record []byte) []byte) {
	if old := m.server.Swap(&server); old == nil && m.client.partner {
		m.client.done.Go(m.greets)
	}
}

// greetPause is between two looks for a new session with the sequencer, greetAgain behind a greeting that had no answer.
const (
	greetPause = 100 * time.Millisecond
	greetAgain = time.Second
)

// greets asks the sequencer for the root on each new session until it has an answer, so that the sequencer knows that this node takes
// its clients' calls there (labRoute.heard). It ends with the mount.
func (m *LabMount) greets() {
	var greeted record.UUID
	for pause := greetPause; !m.Failed() && !m.ended(); {
		if session, ok := m.client.sessionNow(); ok && session != greeted {
			pause = greetAgain
			root, err := m.client.Root()
			if err == nil && m.once(m.client.ctx, fsapi.Cred{}, fsapi.Command{Operation: fsapi.Getattr, Mount: root.Home, Object: root}, nil).Code == fsapi.OK {
				greeted, pause = session, greetPause
			}
		}
		select {
		case <-m.client.ctx.Done():
			return
		case <-time.After(pause):
		}
	}
}

// sessionNow is the READY session with the sequencer, if there is one.
func (c *Client) sessionNow() (record.UUID, bool) {
	a, _, err := c.repl.clientAuthority()
	if err != nil {
		return record.UUID{}, false
	}
	h, _, err := c.session(a)
	return h.Session, err == nil
}

// relayedOn is the key of a *relayedCall, in the context of a call that A passed on.
type relayedOn struct{}

type relayedCall struct {
	session fsapi.UUID // on which A passed it on
	left    atomic.Bool
}

// relayed is the session on which A passed on the call of ctx, if it did.
func relayed(ctx context.Context) (session fsapi.UUID, ok bool) {
	if call, _ := ctx.Value(relayedOn{}).(*relayedCall); call != nil {
		return call.session, true
	}
	return session, false
}

// leaves says, with LabPartner, that nobody waits for the answer of the call of ctx any more: A passed it on on a session that has ended, and told
// its client IO. One worker runs all that A passes on (labRoute.serve), so such a call must not wait for a slot or an outcome that may come only
// with a takeover. The next ones, on a new session, would wait behind it.
func (m *LabMount) leaves(ctx context.Context) bool {
	call, _ := ctx.Value(relayedOn{}).(*relayedCall)
	if call == nil || !m.client.partner {
		return false
	}
	if !call.left.Load() && !m.client.repl.auth.Ready(call.session) {
		call.left.Store(true)
	}
	return call.left.Load()
}

// left says that a wait of the call of ctx ended by leaves.
func left(ctx context.Context) bool {
	call, _ := ctx.Value(relayedOn{}).(*relayedCall)
	return call != nil && call.left.Load()
}

// answer runs a call that A passed on, on that session. Once it has ended, A's client was told IO. It may have written the same
// file again since, through another node, so the call begins no change any more (Client.sendOnce).
func (m *LabMount) answer(session fsapi.UUID, record []byte) []byte {
	if server := m.server.Load(); server != nil {
		return (*server)(context.WithValue(context.WithoutCancel(m.client.ctx), relayedOn{}, &relayedCall{session: session}), record)
	}
	return nil // not listening yet: A's client connects again
}

// Dispatch runs q to its end before it returns.
func (m *LabMount) Dispatch(ctx context.Context, r *fsapi.Request, q fsapi.Command) error {
	if err := r.Validate(); err != nil {
		return err
	}
	return r.Completion().Complete(m.call(ctx, r.Credentials(), q))
}

// Failed reports that the mount has ended for good: every call answers IO. A mount with LabPartner whose node leads now has ended too, but
// its export goes on as a relay (Leads), so that is no failure, and its calls are told to come again.
func (m *LabMount) Failed() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	gone := m.bound && !m.client.labLive(m.header)
	if m.client.survives {
		gone = m.leads()
	}
	if !m.failed && gone {
		m.end()
	}
	return m.failed && !m.Leads()
}

// Leads says that this node became the sequencer, with LabPartner: then LabRelay passes the calls of its clients on.
func (m *LabMount) Leads() bool { return m.client.partner && m.leads() }

func (m *LabMount) ended() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.failed
}

// Lost ends the mount.
func (m *LabMount) Lost() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.end()
}

// end needs m.mu. A learns of it by the end of the session.
func (m *LabMount) end() {
	if m.failed {
		return
	}
	m.failed = true
	if m.client.survives { // no header was bound
		if h, err := m.client.labHeader(); err == nil {
			m.header = h
		}
	}
	m.client.repl.CloseSession(m.header.Session)
}

func (m *LabMount) call(ctx context.Context, cred fsapi.Cred, q fsapi.Command) fsapi.Result {
	if m.Failed() {
		return failed(fsapi.IO)
	}
	if m.ended() { // Leads
		return failed(fsapi.Unavailable)
	}
	if err := m.resolve(&q); err != nil {
		return failed(err)
	}
	q.Unpinned = false // no reference holds anything here
	switch q.Operation {
	case fsapi.Open:
		return m.open(ctx, cred, q)
	case fsapi.Release, fsapi.Forget, fsapi.Reap:
		return fsapi.Result{}
	case fsapi.Lookup:
		q.Unreferenced = true
		return m.run(ctx, cred, q)
	case fsapi.Getattr, fsapi.Read, fsapi.Readdir, fsapi.Readlink:
		return m.run(ctx, cred, q)
	case fsapi.Sync:
		return m.sync(ctx, cred, q)
	case fsapi.Create:
		return m.create(ctx, cred, q)
	case fsapi.Truncate:
		if q.TruncateTimes.MtimeNow && q.TruncateTimes.Mtime == nil {
			q.TruncateTimes.MtimeNow = false // every truncation sets it
		}
	case fsapi.Setattr:
		if code := m.now(ctx, cred, &q); code != fsapi.OK {
			return failed(code)
		}
		r := m.change(ctx, cred, q)
		r.NotOwner = r.Code == fsapi.Permission // A's denial does not say it, but no other rule refuses this one
		return r
	case fsapi.Write, fsapi.Mkdir, fsapi.SymlinkOp, fsapi.LinkOp, fsapi.Unlink, fsapi.Rmdir, fsapi.RenameOp:
	default:
		return failed(fsapi.Unsupported)
	}
	return m.change(ctx, cred, q)
}

// resolve replaces a handle by its object. A Release also closes it.
func (m *LabMount) resolve(q *fsapi.Command) error {
	if q.Handle == 0 {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	h, ok := m.handles[q.Handle]
	if !ok || q.Generation != m.client.view || q.Object.Valid() && q.Object != h.object {
		return fsapi.Stale
	}
	switch {
	case q.Operation == fsapi.Release:
		delete(m.handles, q.Handle)
	case q.Operation == fsapi.Read && h.access == fsapi.WriteOnly,
		(q.Operation == fsapi.Write || q.Operation == fsapi.Truncate) && h.access == fsapi.ReadOnly:
		return fsapi.Permission
	}
	q.Object, q.Handle, q.Generation = h.object, 0, fsapi.UUID{}
	return nil
}

// open checks only that the file is there. A checks the caller's permission
// at every READ and WRITE, against the mode of that moment.
func (m *LabMount) open(ctx context.Context, cred fsapi.Cred, q fsapi.Command) fsapi.Result {
	if q.Flags != (fsapi.OpenFlags{Access: q.Flags.Access}) || q.Flags.Validate() != nil {
		return failed(fsapi.Unsupported)
	}
	r := m.run(ctx, cred, fsapi.Command{Operation: fsapi.Getattr, Mount: q.Mount, Object: q.Object})
	switch {
	case r.Code != fsapi.OK:
		return r
	case r.Attr == nil:
		return failed(fsapi.IO)
	case r.Attr.Kind == fsapi.Directory:
		return failed(fsapi.IsDirectory)
	case r.Attr.Kind != fsapi.Regular:
		return failed(fsapi.Invalid)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.handles) >= maxMountHandles {
		return failed(fsapi.Busy)
	}
	m.next++
	m.handles[m.next] = mountHandle{q.Object, q.Flags.Access}
	return fsapi.Result{Attr: r.Attr, Handle: m.next, Generation: m.client.view}
}

// create makes a file without a handle. The client path only knows an exclusive
// CREATE, so one that takes an existing file looks it up when there is one.
func (m *LabMount) create(ctx context.Context, cred fsapi.Cred, q fsapi.Command) fsapi.Result {
	exclusive, truncate := q.Flags.Exclusive, q.Flags.Truncate
	q.Flags = clientFlags
	for range 3 { // a file can go between the two looks
		r := m.change(ctx, cred, q)
		if r.Code != fsapi.Exists || exclusive {
			return r
		}
		r = m.run(ctx, cred, fsapi.Command{Operation: fsapi.Lookup, Mount: q.Mount, Parent: q.Parent, Name: q.Name, Unreferenced: true})
		if r.Code == fsapi.NotFound {
			continue
		}
		if r.Code != fsapi.OK || r.Attr == nil {
			return r
		}
		if r.Attr.Kind != fsapi.Regular {
			return failed(fsapi.Exists)
		}
		if truncate {
			return m.change(ctx, cred, fsapi.Command{Operation: fsapi.Truncate, Mount: q.Mount, Object: r.Attr.Object})
		}
		return r
	}
	return failed(fsapi.Unavailable)
}

// now gives a SETATTR of "now" this node's clock, since a request carries the
// time itself. That asks for more than the caller did: only the owner may set a
// given time, and everybody who may write the current one. So it is done for
// the owner and for root. Another caller who may write is told that it is not
// supported.
func (m *LabMount) now(ctx context.Context, cred fsapi.Cred, q *fsapi.Command) fsapi.Errno {
	a := &q.Attributes
	if !a.AtimeNow && !a.MtimeNow {
		return fsapi.OK
	}
	r := m.run(ctx, cred, fsapi.Command{Operation: fsapi.Getattr, Mount: q.Mount, Object: q.Object})
	if r.Code != fsapi.OK {
		return r.Code
	}
	if r.Attr == nil {
		return fsapi.IO
	}
	if cred.UID != 0 && cred.UID != r.Attr.UID {
		write := r.Attr.Mode & 0o002
		if cred.GID == r.Attr.GID || slices.Contains(cred.Groups, r.Attr.GID) {
			write = r.Attr.Mode & 0o020
		}
		if write == 0 {
			return fsapi.Permission
		}
		return fsapi.Unsupported
	}
	t := time.Now()
	at := fsapi.Timestamp{Seconds: t.Unix(), Nanoseconds: uint32(t.Nanosecond())}
	if a.AtimeNow {
		a.AtimeNow, a.Atime = false, &at
	}
	if a.MtimeNow {
		a.MtimeNow, a.Mtime = false, &at
	}
	return fsapi.OK
}

// mountRoomWait bounds how long a change waits for a full view that is about to retire.
// The kernel would wait 5 s before it asks again, and most passes take less. It is far
// below A's 30 s for a call that it passed on.
const (
	mountRoomWait = 5 * time.Second
	mountRoomPoll = 50 * time.Millisecond
)

// change runs one mutation. With retirement one that A refused for now is asked again for a
// while: Unavailable says that it had no effect, and a refused request leaves nothing behind.
func (m *LabMount) change(ctx context.Context, cred fsapi.Cred, q fsapi.Command) fsapi.Result {
	only, passed := relayed(ctx)
	for end := time.Now().Add(mountRoomWait); ; {
		r := m.changeOnce(ctx, cred, q)
		if passed && !m.client.repl.auth.Ready(only) {
			return r // no other try can begin it
		}
		if r.Code != fsapi.Unavailable || !m.client.forgets || m.Failed() || m.ended() || !time.Now().Before(end) {
			return r
		}
		select {
		case <-ctx.Done():
			return r
		case <-m.client.halted.Done():
			return r
		case <-time.After(mountRoomPoll):
		}
	}
}

// changeOnce takes no change for which no barrier would be left: that one could never be
// confirmed. With retirement there is always one (keptSyncs).
func (m *LabMount) changeOnce(ctx context.Context, cred fsapi.Cred, q fsapi.Command) fsapi.Result {
	m.mu.Lock()
	if !m.client.forgets && m.changes+uint64(m.running) >= uint64(m.client.barrierLimit) {
		m.mu.Unlock()
		return failed(fsapi.NoSpace)
	}
	m.running++
	m.mu.Unlock()
	r := m.run(ctx, cred, q)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.running--
	switch r.Code {
	case fsapi.OK:
		m.changes++
	case fsapi.IO: // it may have taken effect
		if left(ctx) {
			m.changes++ // so the next sync covers it
		} else {
			m.end()
		}
	}
	return r
}

// sync returns once a barrier covers every change that ended before the call.
// A barrier covers the whole volume, and C is its only origin, so one that
// started after the last change serves every file: no second one is needed. Of
// callers that come together the first sends it and the others wait. So there are
// never more barriers than changes, and without retirement the client's barrierLimit
// bounds both.
func (m *LabMount) sync(ctx context.Context, cred fsapi.Cred, q fsapi.Command) fsapi.Result {
	if err := checkSync(q); err != nil {
		return failed(err)
	}
	if !m.turn(ctx) {
		return failed(fsapi.IO)
	}
	defer m.barrier.Unlock()
	m.mu.Lock()
	seen := m.changes
	done := m.covered >= seen
	m.mu.Unlock()
	if done {
		return fsapi.Result{}
	}
	run := m.run
	if m.client.survives {
		run = m.syncs
	}
	r := run(ctx, cred, q)
	switch r.Code {
	case fsapi.OK:
	case fsapi.NotFound, fsapi.Stale, fsapi.Invalid:
		return r // about the object: no barrier was sent
	default:
		if !left(ctx) {
			m.Lost()
		}
		return failed(fsapi.IO)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.covered = max(m.covered, seen)
	return r
}

// turn takes m.barrier. False: the call left before (leaves). It keeps its place among the syncs that wait, so busy clients of this
// node do not starve those of A.
func (m *LabMount) turn(ctx context.Context) bool {
	if _, passed := relayed(ctx); !passed || !m.client.partner {
		m.barrier.Lock()
		return true
	}
	got := make(chan struct{})
	go func() { m.barrier.Lock(); close(got) }()
	for {
		select {
		case <-got:
			return true
		case <-time.After(doubtPause):
			if m.leaves(ctx) {
				go func() { <-got; m.barrier.Unlock() }()
				return false
			}
		}
	}
}

func (m *LabMount) run(ctx context.Context, cred fsapi.Cred, q fsapi.Command) fsapi.Result {
	if m.client.survives {
		return m.over(ctx, cred, q)
	}
	return m.once(ctx, cred, q, nil)
}

// once is one command of the client path. An admitted one is never left.
func (m *LabMount) once(ctx context.Context, cred fsapi.Cred, q fsapi.Command, d *doubt) fsapi.Result {
	r := fsapi.NewRequest(cred)
	only, _ := relayed(ctx)
	if err := m.client.admit(ctx, r, q, clientJob{clientCall: clientCall{doubt: d, only: only}}); err != nil {
		return failed(err)
	}
	out, err := r.Completion().Wait(context.WithoutCancel(ctx))
	if err != nil {
		return failed(fsapi.IO)
	}
	return out
}
