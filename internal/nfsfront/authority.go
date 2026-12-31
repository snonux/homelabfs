package nfsfront

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Authority is the serving authority of one NFS front end (task 755, NFS4).
// It implements the Cache domain rule of docs/NFS-guest-path.md: the front
// end is the domain that closes before another authority serves.
//
//   - While not serving, every NFS procedure that reads or changes the volume
//     answers NFS3ERR_JUKEBOX before anything reaches the service, so the
//     client waits and retries and no stale answer is given. If the service
//     reports a final refusal (failed for good), it answers NFS3ERR_IO
//     instead (task 865): that state cannot end, so waiting would hang.
//     A view's claim source (claim.go) can refuse calls while serving too.
//   - The domain is the registry of bound connections: a connection is bound
//     by the first volume call that arrives on it while serving, also one
//     that the view's claim then refuses, and stays bound
//     until its owner goroutine has closed its socket (conn.go). Only a bound
//     connection can carry a reply under this authority. A connection that
//     never had a volume call admitted answers only NULL, MOUNT and refusals
//     without volume state: JUKEBOX, NFS3ERR_IO (a final refusal or a refused
//     claim) and RPC errors such as a refused authentication flavor.
//   - Revoke stops admission, asks every bound connection to end with a
//     reset (linger 0: unsent bytes are discarded), and waits until the
//     registry is empty and no admitted call is left. A call admitted before
//     Revoke has its reply dropped, because its epoch check fails.
//   - "Closed" has one meaning: no call is admitted and the registry is
//     empty. Every bound socket has then been closed by its owner, so no byte
//     of an old reply can leave, and every admitted call has returned from
//     the service, so no command of the old epoch can still take effect.
//     Revoke returns nil exactly then, Quiesced reports exactly that, and
//     Grant needs it. If it is not reached within the drain limit (or ctx),
//     Revoke returns ErrNotClosed and the domain stays not closed (fail
//     closed); Revoke may be called again.
//   - Grant starts a new, strictly larger epoch.
//
// NULL, MOUNT and protocol-level refusals normally carry no volume state
// and are answered in every state. The M1 lab profile binds its entire
// session, including NULL and MOUNT, to one epoch. If a dispatched RPC
// loses its confirmation, that authority can never become quiescent.
type Authority struct {
	mu          sync.Mutex
	epoch       uint64 // last granted epoch; 0 means never granted
	serving     bool
	unconfirmed bool // a lost M1 observation permanently excludes handover
	active      int  // admitted calls not yet finished (in the service or replying)
	// bound is the registry: connections that had a volume call admitted.
	bound map[*served]struct{}
	// closed wakes Revoke on quiescence or a permanently lost observation.
	closed chan struct{}
	// drain bounds how long Revoke waits for the domain to close.
	drain time.Duration
	// servers are the front ends under this authority (RevokeAll).
	servers []*Server
}

// DefaultDrainLimit is how long Revoke waits for the domain to close.
const DefaultDrainLimit = 5 * time.Second

// NewAuthority returns an authority that is not serving, with the default
// drain limit.
func NewAuthority() *Authority {
	return &Authority{bound: make(map[*served]struct{}), drain: DefaultDrainLimit}
}

// ErrNotClosed reports that the domain is not closed: a bound connection or
// an admitted call of an earlier epoch is still there.
var ErrNotClosed = errors.New("nfsfront: NFS cache domain not closed")

// Grant starts serving under epoch, which must exceed every earlier epoch.
// It fails closed while serving or while the domain is not closed.
func (a *Authority) Grant(epoch uint64) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch {
	case epoch <= a.epoch:
		return fmt.Errorf("nfsfront: %w: epoch %d not above %d", fsapi.Invalid, epoch, a.epoch)
	case a.serving:
		return fmt.Errorf("nfsfront: %w: already serving epoch %d", fsapi.Busy, a.epoch)
	case !a.isClosed():
		return ErrNotClosed
	}
	a.epoch, a.serving = epoch, true
	return nil
}

// Revoke stops admission, signals every bound connection to end with a
// reset, and waits until the domain is closed (see Authority). It returns
// nil once closed, or ErrNotClosed when the drain limit or ctx ends first.
func (a *Authority) Revoke(ctx context.Context) error {
	a.mu.Lock()
	a.serving = false
	conns := make([]*served, 0, len(a.bound))
	for c := range a.bound {
		conns = append(conns, c)
	}
	if a.closed == nil {
		a.closed = make(chan struct{})
	}
	closed := a.closed
	a.settle()
	a.mu.Unlock()
	for _, c := range conns {
		c.signal(endReset)
	}
	limit := time.NewTimer(a.drain)
	defer limit.Stop()
	select {
	case <-closed:
		return a.observationError()
	case <-ctx.Done():
	case <-limit.C:
	}
	if a.Quiesced() {
		return nil
	}
	return ErrNotClosed
}

// RevokeAll is Revoke for a client that is gone without having unmounted, before
// another one is served at the same address (task xb5). Revoke lets a connection live
// that had no call admitted, and what it carries is admitted after the next Grant.
// RevokeAll also ends every connection that was accepted, and reopens the listeners,
// which resets what waits in their accept queues. Once it has returned nil, nothing
// that was sent before it was called is ever served. Otherwise it returns an error, and
// may be called again; a listener that could not be reopened stays closed until then
// (ListenerLost).
func (a *Authority) RevokeAll(ctx context.Context) error {
	if err := a.Revoke(ctx); err != nil {
		return err
	}
	a.mu.Lock()
	servers := slices.Clone(a.servers)
	a.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, a.drain)
	defer cancel()
	var err error
	for _, s := range servers {
		err = errors.Join(err, s.renew(ctx))
	}
	return err
}

// ListenerLost reports that RevokeAll could not reopen a listener: nobody can connect
// there until a later RevokeAll returns nil.
func (a *Authority) ListenerLost() bool {
	a.mu.Lock()
	servers := slices.Clone(a.servers)
	a.mu.Unlock()
	return slices.ContainsFunc(servers, (*Server).listenerLost)
}

// Quiesced reports that the domain is closed: not serving, no bound
// connection and no admitted call. It is the same condition Revoke waits
// for; NFS5 needs no other.
func (a *Authority) Quiesced() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.isClosed()
}

func (a *Authority) isClosed() bool {
	return !a.unconfirmed && !a.serving && len(a.bound) == 0 && a.active == 0
}

// settle wakes waiters on closure or permanent failure. Callers hold mu.
func (a *Authority) settle() {
	if a.closed != nil && (a.isClosed() || a.unconfirmed) {
		close(a.closed)
		a.closed = nil
	}
}

// Serving reports the current epoch and whether calls are admitted.
func (a *Authority) Serving() (uint64, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.epoch, a.serving
}

// admit counts one call under the current epoch and binds its connection
// (nil for calls without one, as in the fuzz tests); ok is false when not
// serving.
func (a *Authority) admit(c *served) (epoch uint64, ok bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.serving {
		return 0, false
	}
	a.active++
	if c != nil {
		a.bound[c] = struct{}{}
	}
	return a.epoch, true
}

// unbind removes a connection from the registry. Its owner calls it only
// after the socket's Close has returned.
func (a *Authority) unbind(c *served) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.bound, c)
	a.settle()
}

// current reports whether epoch still holds; a reply may start only then.
func (a *Authority) current(epoch uint64) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.serving && a.epoch == epoch
}

// done ends one admitted call after its reply was written or dropped.
func (a *Authority) done() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.active--
	a.settle()
}

// gated reports whether an NFS call reads or changes volume state, so it
// must be admitted by the authority. NULL, unknown procedures and refused
// flavors answer without touching the service.
func gated(c *call) bool {
	return c.proc != procNull && c.proc <= procCommit && c.flavor == authSys
}

// failedForGood reports that the service refuses for good, as told by
// Config.FinalRefusal (tasks 565, 1b5). Checked only for a call that was
// not admitted: the final refusal wins over the not-serving JUKEBOX (task
// 865), because a volume that cannot serve again would otherwise keep a hard
// mount retrying without end. It reads no volume state and nothing reaches
// the service.
func (s *Server) failedForGood() bool {
	if s.c.FinalRefusal == nil {
		return false
	}
	_, final := s.c.FinalRefusal.FinalRefusal()
	return final
}

// checked answers one NFSv3 call that passed admission: a mutation through a
// read-only view answers ROFS (view.go), and handles of deleted or foreign
// objects, of another generation (mount.go), or of objects outside a subtree
// view (confine.go), answer STALE, before the call reaches the service.
func (s *Server) checked(ctx context.Context, c *call) []byte {
	if !gated(c) {
		return s.nfs(ctx, c)
	}
	if s.c.Relay != nil {
		return s.relay(ctx, c)
	}
	if s.c.ObjectMode {
		return s.objectCall(ctx, c)
	}
	if s.c.View.ReadOnly && mutates(c.proc) {
		return refused(c, nfs3ErrROFS)
	}
	// The call is in flight on the objects its handles name until its
	// reply is ready (task 265, refs.go).
	d := *c.args
	ids, old := s.argHandles(&d, c.proc)
	if old {
		return refused(c, nfs3ErrStale)
	}
	s.refs.begin(c.cred, ids)
	s.checkCache(ctx, c.epoch)
	defer func() {
		s.releaseAll(ctx, s.refs.end(ids))
		s.releaseAll(ctx, s.refs.expire())
	}()
	defer s.hold(c.proc)()
	if err := s.confine(ctx, ids); err != nil {
		return refused(c, objectStatus(err))
	}
	if s.staleHandles(ctx, c) {
		return refused(c, nfs3ErrStale)
	}
	return s.nfs(ctx, c)
}

// refused is the reply to a call refused before it ran, without attributes.
func refused(c *call, status uint32) []byte {
	e := accepted(c.xid, acceptSuccess)
	fail(e, c.proc, status)
	return e.b
}
