package nfsfront

import (
	"context"
	"errors"
	"fmt"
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
//     client waits and retries and no stale answer is given.
//   - Revoke stops admission at once. A call admitted earlier may still be in
//     the service (which owns an admitted command); its reply is dropped and
//     its connection closed, because its epoch check fails.
//   - The only replies that can still be written are those whose epoch check
//     passed before Revoke began. Revoke lets them and the service calls
//     finish for up to the drain limit. Then it resets every connection
//     attached to the authority (linger 0: bytes still in a socket's send
//     buffer are discarded, not sent) and reports the domain closed once
//     every reply write has returned. A client that stops reading therefore
//     cannot keep the domain open, and no byte of an old reply goes on the
//     wire after "closed". Clients reconnect and get JUKEBOX.
//   - Grant starts a new, strictly larger epoch, and only once no call of an
//     earlier epoch remains in the service.
//
// NULL, MOUNT and protocol-level refusals carry no volume state and are
// answered in every state.
type Authority struct {
	mu      sync.Mutex
	epoch   uint64 // last granted epoch; 0 means never granted
	serving bool
	active  int // admitted calls not yet finished (in the service or replying)
	sending int // replies whose epoch check passed and whose write has not returned
	// conns holds a reset function per attached connection.
	conns   map[uint64]func()
	nextID  uint64
	drained chan struct{} // closed when active reaches zero after a Revoke
	quiet   chan struct{} // closed when sending reaches zero after a reset
	// drain bounds how long Revoke waits before it cuts replies in flight.
	drain time.Duration
}

// DefaultDrainLimit is how long Revoke lets admitted calls finish before it
// resets the connections.
const DefaultDrainLimit = 5 * time.Second

// cutWait bounds the wait for reply writes to return after the reset. A
// write on a closed socket returns at once; this guards a broken platform.
const cutWait = 5 * time.Second

// replyWriteTimeout is the write deadline of one reply, so a stalled client
// cannot hold a connection goroutine forever even while serving.
const replyWriteTimeout = 30 * time.Second

// NewAuthority returns an authority that is not serving, with the default
// drain limit.
func NewAuthority() *Authority {
	return &Authority{conns: make(map[uint64]func()), drain: DefaultDrainLimit}
}

// ErrNotClosed reports that the domain is not closed: Grant was asked while
// calls of an earlier epoch are still in the service, or a cut reply write
// did not return.
var ErrNotClosed = errors.New("nfsfront: NFS cache domain not closed")

// Grant starts serving under epoch, which must exceed every earlier epoch.
// It fails closed while serving or while calls of a revoked epoch remain.
func (a *Authority) Grant(epoch uint64) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch {
	case epoch <= a.epoch:
		return fmt.Errorf("nfsfront: %w: epoch %d not above %d", fsapi.Invalid, epoch, a.epoch)
	case a.serving:
		return fmt.Errorf("nfsfront: %w: already serving epoch %d", fsapi.Busy, a.epoch)
	case a.active != 0:
		return ErrNotClosed
	}
	a.epoch, a.serving = epoch, true
	return nil
}

// Revoke stops admission, waits until every admitted call has finished or
// the drain limit (or ctx) ends, then resets every attached connection. It
// returns nil when the domain is closed: from then on no byte of a reply of
// the revoked epoch is written or sent. Calls still running in the service
// after the drain never reply; Grant waits for them.
func (a *Authority) Revoke(ctx context.Context) error {
	a.mu.Lock()
	a.serving = false
	if a.active == 0 {
		a.mu.Unlock()
		return a.reset()
	}
	if a.drained == nil {
		a.drained = make(chan struct{})
	}
	drained, limit := a.drained, time.NewTimer(a.drain)
	a.mu.Unlock()
	defer limit.Stop()
	select {
	case <-drained:
	case <-ctx.Done():
	case <-limit.C:
	}
	return a.reset()
}

// reset resets every attached connection and waits until every reply write
// has returned.
func (a *Authority) reset() error {
	a.mu.Lock()
	resets := make([]func(), 0, len(a.conns))
	for _, r := range a.conns {
		resets = append(resets, r)
	}
	var quiet chan struct{}
	if a.sending != 0 {
		if a.quiet == nil {
			a.quiet = make(chan struct{})
		}
		quiet = a.quiet
	}
	a.mu.Unlock()
	for _, r := range resets {
		r()
	}
	if quiet == nil {
		return nil
	}
	select {
	case <-quiet:
		return nil
	case <-time.After(cutWait):
		return fmt.Errorf("%w: a reply write did not return after the reset", ErrNotClosed)
	}
}

// Serving reports the current epoch and whether calls are admitted.
func (a *Authority) Serving() (uint64, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.epoch, a.serving
}

// admit counts one call under the current epoch; ok is false when not serving.
func (a *Authority) admit() (epoch uint64, ok bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.serving {
		return 0, false
	}
	a.active++
	return a.epoch, true
}

// attach registers the reset function of one connection; the returned
// function detaches it.
func (a *Authority) attach(reset func()) (detach func()) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.nextID++
	id := a.nextID
	a.conns[id] = reset
	return func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		delete(a.conns, id)
	}
}

// beginReply lets a reply start only while epoch still holds; endReply must
// follow once its write returned.
func (a *Authority) beginReply(epoch uint64) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.serving || a.epoch != epoch {
		return false
	}
	a.sending++
	return true
}

func (a *Authority) endReply() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.sending--
	if a.sending == 0 && a.quiet != nil {
		close(a.quiet)
		a.quiet = nil
	}
}

// done ends one admitted call after its reply was written or dropped.
func (a *Authority) done() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.active--
	if a.active == 0 && a.drained != nil {
		close(a.drained)
		a.drained = nil
	}
}

// gated reports whether an NFS call reads or changes volume state, so it
// must be admitted by the authority. NULL, unknown procedures and refused
// flavors answer without touching the service.
func gated(c *call) bool {
	return c.proc != procNull && c.proc <= procCommit && c.flavor == authSys
}

// admitted answers one NFSv3 call under the authority. held reports a call
// counted by the authority; the caller checks the epoch before replying and
// then calls done.
func (s *Server) admitted(ctx context.Context, c *call) (reply []byte, epoch uint64, held bool) {
	if !gated(c) {
		return s.nfs(ctx, c), 0, false
	}
	epoch, ok := s.auth.admit()
	if !ok {
		e := accepted(c.xid, acceptSuccess)
		fail(e, c.proc, nfs3ErrJukebox)
		return e.b, 0, false
	}
	if s.staleHandles(ctx, c) {
		e := accepted(c.xid, acceptSuccess)
		fail(e, c.proc, nfs3ErrStale)
		return e.b, epoch, true
	}
	return s.nfs(ctx, c), epoch, true
}
