package nfsfront

import (
	"container/list"
	"context"
	"encoding/binary"
	"errors"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Open-handle cache (task h55, NFS12).
//
// NFSv3 has no open or close, and NFS1 opened and released a service handle
// for every READ and WRITE. The cache keeps that handle between calls. It
// lives inside the reference table (refs.go, task 265) and follows its drop
// rules; it adds no second lifetime:
//
//   - A handle is cached on the table's entry of its object, never on an
//     unlinked one, and counts as a front-end reference (Holds): the
//     service does not retire the object while it is cached, and offers it
//     for reclaim when the last one goes. It is dropped with the entry by
//     265's rules: at once on unlink with no call in flight, by the
//     reference LRU, and on Close (a restart). A handle also goes when unused
//     for IdleRelease, by the cache's own LRU, and when a call finds its
//     object without names.
//   - An object reached without LOOKUP (after a restart a client keeps its
//     file handles) has no known name, so a REMOVE or a RENAME over it could
//     not find it. While such a handle is cached, REMOVE and RENAME look the
//     target name up first and keep that reference (265's LOOKUP rule), so
//     the unlink drops the handles at once.
//   - The key is (object, caller identity, access mode). The identity is uid,
//     gid and the sorted group list, so a handle is never reused by another
//     user, nor by the same uid with other groups.
//   - On reuse, fresh attributes are read first. The call answers STALE when
//     the object has no names left. When mode, owner or group changed since
//     the open, the handle is released and the call opens anew, so the
//     service checks the permission again. These are the only inputs of the
//     open check of fsservice.UnixPermissions; a new policy revision needs a
//     new service and therefore a new front end.
//   - Each handle carries the epoch it was opened under. A call under another
//     epoch releases every cached handle first, and a handle is never used
//     under another epoch (Cache domain rule, docs/NFS-guest-path.md). While
//     the authority is revoked nothing reaches the service (fail closed, as
//     265's references); the release happens under the next grant or at
//     Close while held.
//   - A final refusal (FinalRefuser) drops the whole cache at the next call.
//   - A call takes its handle out of the cache and puts it back when done, so
//     a handle in use is never in the cache and no drop rule or eviction can
//     release it. Two calls with the same key open two handles; the second
//     put releases the extra one.
//   - Bounded: at most OpenHandles cached handles; beyond that the least
//     recently used is released. Unused for IdleRelease, a handle is released.

// Defaults of the open-handle cache.
const (
	DefaultOpenHandles = 256
	maxOpenHandles     = 1 << 14
)

// openKey is a caller identity and an access mode.
type openKey struct {
	cred   string
	access fsapi.AccessMode
}

// credKey encodes the parts of a credential that permission checks read.
func credKey(c fsapi.Cred) string {
	groups := slices.Clone(c.Groups)
	slices.Sort(groups)
	groups = slices.Compact(groups)
	b := make([]byte, 0, 8+4*len(groups))
	b = binary.BigEndian.AppendUint32(b, c.UID)
	b = binary.BigEndian.AppendUint32(b, c.GID)
	for _, g := range groups {
		b = binary.BigEndian.AppendUint32(b, g)
	}
	return string(b)
}

// cachedOpen is one service open handle and what it was checked against.
type cachedOpen struct {
	handle   fsapi.OpenHandle
	gen      fsapi.UUID
	cred     fsapi.Cred
	epoch    uint64
	kind     fsapi.Kind
	mode     uint16
	uid, gid uint32
}

// openedWith records the attributes an open was checked against.
func openedWith(o cachedOpen, a *fsapi.Attr) cachedOpen {
	o.kind, o.mode, o.uid, o.gid = a.Kind, a.Mode, a.UID, a.GID
	return o
}

// sameCheck reports that a's permission inputs equal those at the open.
func (o cachedOpen) sameCheck(a *fsapi.Attr) bool {
	return o.kind == a.Kind && o.mode == a.Mode && o.uid == a.UID && o.gid == a.GID
}

func (o cachedOpen) release(id fsapi.ObjectID) release {
	return release{id: id, cred: o.cred, handle: o.handle, gen: o.gen}
}

type openEntry struct {
	cachedOpen
	r    *ref
	key  openKey
	used time.Time
	elem *list.Element // in refTable.opens
}

// unlinkOpen removes e from the cache only. Callers hold mu.
func (t *refTable) unlinkOpen(e *openEntry) release {
	delete(e.r.opens, e.key)
	t.opens.Remove(e.elem)
	return e.release(e.r.id)
}

// dropOpen removes e from the cache. An entry left with no lookup
// reference, no call in flight and no cached handle is removed as end
// would, which offers a refused orphan for reclaim. Callers hold mu.
func (t *refTable) dropOpen(e *openEntry) []release {
	out := []release{t.unlinkOpen(e)}
	if r := e.r; !r.held && r.inflight == 0 && len(r.opens) == 0 && t.refs[r.id] == r {
		out = append(out, t.remove(r)...)
	}
	return out
}

// dropOpens removes every cached handle of r, leaving r itself. Callers
// hold mu.
func (t *refTable) dropOpens(r *ref) []release {
	var out []release
	for _, e := range r.opens {
		out = append(out, t.unlinkOpen(e))
	}
	return out
}

// dropAllOpensLocked empties the cache. Callers hold mu.
func (t *refTable) dropAllOpensLocked() []release {
	var out []release
	for t.opens.Len() > 0 {
		out = append(out, t.dropOpen(t.opens.Front().Value.(*openEntry))...)
	}
	return out
}

// nameless reports a cached handle on an entry that knows no name.
func (t *refTable) nameless() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	for e := t.opens.Front(); e != nil; e = e.Next() {
		if len(e.Value.(*openEntry).r.names) == 0 {
			return true
		}
	}
	return false
}

// dropAllOpens empties the cache (final refusal, a full service).
func (t *refTable) dropAllOpens() []release {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.dropAllOpensLocked()
}

// setEpoch records the epoch of an admitted call. A new epoch releases
// every cached handle of the earlier one.
func (t *refTable) setEpoch(epoch uint64) []release {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.setEpochLocked(epoch)
}

func (t *refTable) setEpochLocked(epoch uint64) []release {
	if epoch == t.epoch {
		return nil
	}
	t.epoch = epoch
	return t.dropAllOpensLocked()
}

// takeOpen hands the cached handle of (id, cred, access) to one call and
// removes it from the cache; hit is false when none is cached. stale lists
// handles of an earlier epoch to release first.
func (t *refTable) takeOpen(id fsapi.ObjectID, cred fsapi.Cred, access fsapi.AccessMode, epoch uint64) (o cachedOpen, hit bool, stale []release) {
	t.mu.Lock()
	defer t.mu.Unlock()
	stale = t.setEpochLocked(epoch)
	r := t.refs[id]
	if r == nil {
		return o, false, stale
	}
	e := r.opens[openKey{cred: credKey(cred), access: access}]
	if e == nil {
		return o, false, stale
	}
	t.unlinkOpen(e)
	return e.cachedOpen, true, stale
}

// putOpen returns a handle after its call (which still counts as in
// flight on id). It is cached when the object is not unlinked, the epoch is
// current, and no handle with the same key is cached; otherwise own
// reports that the caller releases it. evicted lists what LRU gave up.
func (t *refTable) putOpen(id fsapi.ObjectID, cred fsapi.Cred, access fsapi.AccessMode, o cachedOpen) (own bool, evicted []release) {
	t.mu.Lock()
	defer t.mu.Unlock()
	r := t.refs[id]
	key := openKey{cred: credKey(cred), access: access}
	if t.openLimit == 0 || o.epoch == 0 || o.epoch != t.epoch || r == nil || r.unlinked || r.opens[key] != nil {
		return true, nil
	}
	if t.opens.Len() >= t.openLimit {
		evicted = t.dropOpen(t.opens.Back().Value.(*openEntry))
	}
	if r.opens == nil {
		r.opens = make(map[openKey]*openEntry)
	}
	e := &openEntry{cachedOpen: o, r: r, key: key, used: t.now()}
	e.elem = t.opens.PushFront(e)
	r.opens[key] = e
	return false, evicted
}

// expireOpens drops cached handles unused for idle. Callers hold mu.
func (t *refTable) expireOpens(now time.Time) []release {
	var out []release
	for t.opens.Len() > 0 {
		e := t.opens.Back().Value.(*openEntry)
		if now.Sub(e.used) < t.idle {
			break
		}
		out = append(out, t.dropOpen(e)...)
	}
	return out
}

// openCount counts the cached handles usable under epoch.
func (t *refTable) openCount(epoch uint64) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	if epoch != t.epoch {
		return 0
	}
	return t.opens.Len()
}

// CachedHandles counts the cached open handles a call could use now: none
// while the authority is revoked.
func (s *Server) CachedHandles() int {
	epoch, ok := s.auth.Serving()
	if !ok {
		return 0
	}
	return s.refs.openCount(epoch)
}

// dropOpensOf drops the cached handles of id.
func (t *refTable) dropOpensOf(id fsapi.ObjectID) []release {
	t.mu.Lock()
	defer t.mu.Unlock()
	r := t.refs[id]
	if r == nil {
		return nil
	}
	var out []release
	for _, e := range r.opens {
		out = append(out, t.dropOpen(e)...)
	}
	return out
}

// learnName makes the reference table know which object name in dir
// names, when a cached handle on an entry without a known name could be
// that object: it looks the name up and keeps the reference by 265's rule,
// so the unlink that follows finds it (REMOVE, RENAME over a name).
func (s *Server) learnName(ctx context.Context, cred fsapi.Cred, k nameKey) (fsapi.ObjectID, bool) {
	if id, ok := s.refs.named(k); ok || !s.refs.nameless() {
		return id, ok
	}
	res, referenced, err := s.lookupName(ctx, cred, k.dir, k.name)
	if err != nil || res.Attr == nil {
		return fsapi.ObjectID{}, false
	}
	if !referenced {
		// No room for a reference (task 2c5), so no name to keep. The ID is
		// extra caution, which no test holds: it lets the caller drop a
		// cached handle of the object at once and not after IdleRelease.
		return res.Attr.Object, true
	}
	if s.keepRef(ctx, cred, res.Attr.Object, k.dir, k.name) != nil {
		return fsapi.ObjectID{}, false
	}
	return s.refs.named(k)
}

// dropDeleted releases the cached handles of an object found without names
// (unlinked by a path the front end did not see), so they keep no orphan
// alive until the idle rule. Its lookup reference keeps 265's rule.
func (s *Server) dropDeleted(ctx context.Context, id fsapi.ObjectID) {
	s.releaseAll(ctx, s.refs.dropOpensOf(id))
}

// releaseOpen releases one handle and reports the service's answer.
func (s *Server) releaseOpen(ctx context.Context, o cachedOpen) error {
	_, err := s.do(ctx, o.cred, fsapi.Command{Operation: fsapi.Release, Handle: o.handle, Generation: o.gen})
	return err
}

// reuse takes the cached handle of (id, cred, access), if any, and checks it
// against fresh attributes. hit is false when the call must open anew; err
// is the call's answer when the object cannot be served (STALE when it has
// no names left).
func (s *Server) reuse(ctx context.Context, cred fsapi.Cred, epoch uint64, id fsapi.ObjectID, access fsapi.AccessMode) (o cachedOpen, hit bool, err error) {
	o, hit, stale := s.refs.takeOpen(id, cred, access, epoch)
	s.releaseAll(ctx, stale)
	if !hit {
		return o, false, nil
	}
	a, err := s.attr(ctx, cred, id)
	if err == nil && o.sameCheck(a) {
		return o, true, nil
	}
	s.releaseAll(ctx, []release{o.release(id)})
	return o, false, err
}

// open opens a service handle for one call. When the service has no
// handle left, the cached ones are released and the open is tried once
// more.
func (s *Server) open(ctx context.Context, cred fsapi.Cred, epoch uint64, id fsapi.ObjectID, access fsapi.AccessMode) (cachedOpen, error) {
	cmd := fsapi.Command{Operation: fsapi.Open, Object: id, Flags: fsapi.OpenFlags{Access: access}}
	res, err := s.do(ctx, cred, cmd)
	if errors.Is(err, fsapi.NoSpace) {
		if out := s.refs.dropAllOpens(); len(out) > 0 {
			s.releaseAll(ctx, out)
			res, err = s.do(ctx, cred, cmd)
		}
	}
	if err != nil {
		return cachedOpen{}, err
	}
	o := cachedOpen{handle: res.Handle, gen: res.Generation, cred: cred, epoch: epoch}
	if res.Attr == nil {
		return o, fsapi.IO
	}
	return openedWith(o, res.Attr), liveAttr(res.Attr)
}

// withOpen runs fn with a service open handle of id for cred: a cached one
// when it still passes its checks, otherwise a new one. After a successful
// fn the handle goes back to the cache; after a failed one, or when the
// cache does not keep it, it is released.
func (s *Server) withOpen(ctx context.Context, cred fsapi.Cred, epoch uint64, id fsapi.ObjectID, access fsapi.AccessMode, fn func(fsapi.OpenHandle, fsapi.UUID) error) error {
	o, hit, err := s.reuse(ctx, cred, epoch, id, access)
	if err != nil {
		return err
	}
	if !hit {
		o, err = s.open(ctx, cred, epoch, id, access)
		if o.handle == 0 && err != nil {
			return err
		}
	}
	if err == nil {
		err = fn(o.handle, o.gen)
	}
	own := true
	if err == nil {
		var evicted []release
		own, evicted = s.refs.putOpen(id, cred, access, o)
		s.releaseAll(ctx, evicted)
	}
	if !own {
		return nil
	}
	rerr := s.releaseOpen(ctx, o)
	if err != nil {
		return err
	}
	return rerr
}

// checkCache applies the cache's authority rules at the start of an
// admitted call: a new epoch and a final refusal drop every cached handle.
func (s *Server) checkCache(ctx context.Context, epoch uint64) {
	s.releaseAll(ctx, s.refs.setEpoch(epoch))
	if s.c.FinalRefusal == nil {
		return
	}
	if _, final := s.c.FinalRefusal.FinalRefusal(); final {
		s.releaseAll(ctx, s.refs.dropAllOpens())
	}
}
