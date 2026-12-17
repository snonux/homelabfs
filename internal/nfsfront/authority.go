package nfsfront

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Authority is the serving authority of one NFS front end (task 755, NFS4).
// It implements the Cache domain rule of docs/NFS-guest-path.md: the front
// end is the domain that closes before another authority serves.
//
//   - While not serving, every NFS procedure that reads or changes the volume
//     answers NFS3ERR_JUKEBOX before anything reaches the service, so the
//     client waits and retries and no stale answer is given.
//   - Revoke stops admission at once. A call admitted under the revoked epoch
//     still finishes inside the service (the service owns an admitted
//     command), but its reply is dropped and its connection closed: no reply
//     leaves under revoked authority. Revoke returns only when no call
//     admitted under the old epoch remains, so the domain is then closed.
//   - Grant starts a new, strictly larger epoch, and only once the domain is
//     closed.
//
// A reply whose authority check passed before Revoke began is the only
// reply that can still be written while Revoke runs, and Revoke waits for
// that write to end. NULL, MOUNT and protocol-level refusals carry no volume
// state and are answered in every state.
type Authority struct {
	mu      sync.Mutex
	epoch   uint64 // last granted epoch; 0 means never granted
	serving bool
	active  int           // admitted calls whose reply is not yet written or dropped
	drained chan struct{} // closed when active reaches zero after a Revoke
}

// NewAuthority returns an authority that is not serving.
func NewAuthority() *Authority { return &Authority{} }

// ErrNotClosed reports that calls admitted under an earlier epoch are still
// running, so another authority must not serve yet.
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

// Revoke stops admission and waits until every admitted call has finished.
// From its first instant no new successful reply starts. If ctx ends first
// it returns ErrNotClosed; admission stays stopped, and the caller must not
// let another authority serve until a later Revoke returns nil.
func (a *Authority) Revoke(ctx context.Context) error {
	a.mu.Lock()
	a.serving = false
	if a.active == 0 {
		a.mu.Unlock()
		return nil
	}
	if a.drained == nil {
		a.drained = make(chan struct{})
	}
	drained := a.drained
	a.mu.Unlock()
	select {
	case <-drained:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("%w: %w", ErrNotClosed, ctx.Err())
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
	if s.staleFirstHandle(ctx, c) {
		e := accepted(c.xid, acceptSuccess)
		fail(e, c.proc, nfs3ErrStale)
		return e.b, epoch, true
	}
	return s.nfs(ctx, c), epoch, true
}
