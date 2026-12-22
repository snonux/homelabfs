package nfsfront

import (
	"container/list"
	"context"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Front-end references (task 265, docs/design/Storage-core-S4-plan.md 5).
//
// NFSv3 has no close, so the front end decides itself when the service
// references it holds end. It holds at most one service lookup reference
// per object (taken by LOOKUP and by the creating calls) and counts the
// calls in flight per object (taken when a call's handles are resolved,
// dropped when its reply is ready). A held reference is dropped (Forget):
//
//   - at once when its object is unlinked and no call on it is in flight;
//     otherwise when the last call in flight on it ends;
//   - after IdleRelease without use of its handle;
//   - by LRU when the table holds References references, never one with a
//     call in flight.
//
// The drop is the "release" of the observer rule: the service reaps the
// orphan when its last reference ends. Open handles still live for one call
// only: a handle reused across calls would skip the open's per-credential
// permission check (decision recorded with task 265). Task h55 caches
// them in this table per caller identity and access mode, re-checked on
// reuse and dropped by the same rules (opencache.go).

// Defaults of the reference table.
const (
	DefaultIdleRelease = 300 * time.Second
	DefaultReferences  = 1024
	maxReferences      = 1 << 16
)

// nameKey is one directory entry through which a reference was taken.
type nameKey struct {
	dir  fsapi.ObjectID
	name string
}

// maxNames bounds the names remembered per reference; a name not
// remembered only delays an unlinked object's drop to the idle rule.
const maxNames = 4

type ref struct {
	id       fsapi.ObjectID
	inflight int
	held     bool // one service lookup reference
	cred     fsapi.Cred
	used     time.Time
	unlinked bool // drop when the last call in flight ends
	pending  bool // the service refused its retirement: reap when free
	names    []nameKey
	elem     *list.Element          // in lru while held
	opens    map[openKey]*openEntry // cached open handles (opencache.go)
}

// release is one reference the table gave up: Forget its lookup (held),
// offer the orphan for reclaim (reap), or Release a cached open handle
// (handle not zero, opencache.go).
type release struct {
	id     fsapi.ObjectID
	cred   fsapi.Cred
	reap   bool
	handle fsapi.OpenHandle
	gen    fsapi.UUID
}

type refTable struct {
	mu    sync.Mutex
	now   func() time.Time
	idle  time.Duration
	limit int
	refs  map[fsapi.ObjectID]*ref
	names map[nameKey]fsapi.ObjectID
	lru   *list.List // held references, most recently used first

	// The open-handle cache (opencache.go).
	openLimit int        // cached handles at most; 0 caches none
	opens     *list.List // cached handles, most recently used first
	epoch     uint64     // epoch of the last admitted call
}

func newRefTable(idle time.Duration, limit int, now func() time.Time) *refTable {
	return &refTable{now: now, idle: idle, limit: limit, refs: make(map[fsapi.ObjectID]*ref), names: make(map[nameKey]fsapi.ObjectID), lru: list.New(), opens: list.New()}
}

func (t *refTable) entry(id fsapi.ObjectID) *ref {
	r := t.refs[id]
	if r == nil {
		r = &ref{id: id}
		t.refs[id] = r
	}
	return r
}

func (t *refTable) touch(r *ref) {
	r.used = t.now()
	if r.elem != nil {
		t.lru.MoveToFront(r.elem)
	}
}

// remove forgets r and its names; it returns what r held, its cached open
// handles first.
func (t *refTable) remove(r *ref) []release {
	out := t.dropOpens(r)
	delete(t.refs, r.id)
	for _, k := range r.names {
		if t.names[k] == r.id {
			delete(t.names, k)
		}
	}
	if r.elem != nil {
		t.lru.Remove(r.elem)
		r.elem = nil
	}
	if r.held {
		return append(out, release{id: r.id, cred: r.cred})
	}
	if r.pending {
		return append(out, release{id: r.id, cred: r.cred, reap: true})
	}
	return out
}

// begin counts a call in flight on each of ids.
func (t *refTable) begin(cred fsapi.Cred, ids []fsapi.ObjectID) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, id := range ids {
		r := t.entry(id)
		r.inflight++
		r.cred = cred
		t.touch(r)
	}
}

// end ends the calls begin counted. An object whose last call ends is
// dropped when it is unlinked, or offered for reclaim when the service
// refused it while the call was in flight.
func (t *refTable) end(ids []fsapi.ObjectID) []release {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []release
	for _, id := range ids {
		r := t.refs[id]
		if r == nil {
			continue
		}
		if r.inflight--; r.inflight > 0 {
			continue
		}
		if r.unlinked || !r.held && len(r.opens) == 0 {
			out = append(out, t.remove(r)...)
		}
	}
	return out
}

// keep records a lookup reference the service just gave the front end for
// id, found under name in dir. extra reports that the table does not keep
// it (it already holds one, or it is full of references in use): the
// caller forgets it now. evicted lists the reference LRU gave up for it.
func (t *refTable) keep(cred fsapi.Cred, id fsapi.ObjectID, k nameKey) (extra bool, evicted []release) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if r := t.refs[id]; r != nil && r.held {
		t.addName(r, k)
		t.touch(r)
		return true, nil
	}
	if t.lru.Len() >= t.limit {
		var victim *ref
		for e := t.lru.Back(); e != nil; e = e.Prev() {
			if c := e.Value.(*ref); c.inflight == 0 {
				victim = c
				break
			}
		}
		if victim == nil {
			return true, nil
		}
		evicted = t.remove(victim)
	}
	r := t.entry(id)
	r.held, r.cred, r.pending = true, cred, false
	r.elem = t.lru.PushFront(r)
	t.addName(r, k)
	t.touch(r)
	return false, evicted
}

func (t *refTable) addName(r *ref, k nameKey) {
	if !k.dir.Valid() {
		return
	}
	if old, ok := t.names[k]; ok && old != r.id {
		if o := t.refs[old]; o != nil {
			o.names = dropName(o.names, k)
		}
	}
	t.names[k] = r.id
	for _, n := range r.names {
		if n == k {
			return
		}
	}
	if len(r.names) == maxNames {
		if t.names[r.names[0]] == r.id {
			delete(t.names, r.names[0])
		}
		r.names = r.names[1:]
	}
	r.names = append(r.names, k)
}

func dropName(names []nameKey, k nameKey) []nameKey {
	out := names[:0]
	for _, n := range names {
		if n != k {
			out = append(out, n)
		}
	}
	return out
}

// named returns the held object known under name in dir.
func (t *refTable) named(k nameKey) (fsapi.ObjectID, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	id, ok := t.names[k]
	return id, ok
}

// unname forgets that name in dir leads to a held object (REMOVE, RMDIR,
// the target of RENAME).
func (t *refTable) unname(k nameKey) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.unnameLocked(k)
}

func (t *refTable) unnameLocked(k nameKey) {
	id, ok := t.names[k]
	if !ok {
		return
	}
	delete(t.names, k)
	if r := t.refs[id]; r != nil {
		r.names = dropName(r.names, k)
	}
}

// rename moves a known name after RENAME.
func (t *refTable) rename(from, to nameKey) {
	t.mu.Lock()
	defer t.mu.Unlock()
	id, ok := t.names[from]
	t.unnameLocked(to)
	if !ok {
		return
	}
	t.unnameLocked(from)
	if r := t.refs[id]; r != nil && r.held {
		t.addName(r, to)
	}
}

// link records a new name of a held object after LINK.
func (t *refTable) link(id fsapi.ObjectID, k nameKey) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if r := t.refs[id]; r != nil && r.held {
		t.addName(r, k)
	}
}

// unlinked marks id as having no names left: it is dropped at once when no
// call on it is in flight, otherwise when the last one ends.
func (t *refTable) unlinked(id fsapi.ObjectID) []release {
	t.mu.Lock()
	defer t.mu.Unlock()
	r := t.refs[id]
	// checkUnlinked passes an id named() found held, but that reference can
	// be dropped (LRU, idle) before this runs, and a call by file handle can
	// then cache a handle on a new entry without one. The opens term drops
	// that handle now instead of at the idle rule (task 965, h55 review N2;
	// TestRefsUnlinkedDropsCachedHandleWithoutLookup).
	if r == nil || !r.held && len(r.opens) == 0 {
		return nil
	}
	r.unlinked = true
	if r.inflight > 0 {
		return nil
	}
	return t.remove(r)
}

// expire drops the held references not used for idle, oldest first; a
// reference with a call in flight is never dropped.
func (t *refTable) expire() []release {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	out := t.expireOpens(now)
	for e := t.lru.Back(); e != nil; {
		r := e.Value.(*ref)
		e = e.Prev()
		if now.Sub(r.used) < t.idle {
			break
		}
		if r.inflight == 0 {
			out = append(out, t.remove(r)...)
		}
	}
	return out
}

// drain drops every held reference with no call in flight (Close).
func (t *refTable) drain() []release {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []release
	for _, r := range t.refs {
		if r.inflight == 0 {
			out = append(out, t.remove(r)...)
		}
	}
	return out
}

// holds reports whether a front-end reference holds id: a held lookup, a
// call in flight or a cached open handle. A refusal it causes is
// remembered, so the object is offered again when the last of them ends.
func (t *refTable) holds(id fsapi.ObjectID) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	r := t.refs[id]
	if r == nil || !r.held && r.inflight == 0 && len(r.opens) == 0 {
		return false
	}
	if !r.held {
		r.pending = true
	}
	return true
}

// held counts the lookup references the table holds.
func (t *refTable) held() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.lru.Len()
}

// Holds reports whether a front-end reference holds the object: a kept
// lookup or a call in flight on it. The local reclamation policy refuses
// to retire such an object (fsservice.LocalReclamation.SetReferences).
// It takes only the table's own lock and never calls the service.
func (s *Server) Holds(id fsapi.ObjectID) bool { return s.refs.holds(id) }

// HeldReferences counts the service lookup references the front end holds.
func (s *Server) HeldReferences() int { return s.refs.held() }

// releaseAll gives up released references: Forget for a held lookup, Reap
// of the one object for an orphan whose retirement a call in flight
// refused, Release for a cached open handle. A failed Forget or Release is
// counted as leaked (see settle).
func (s *Server) releaseAll(ctx context.Context, out []release) {
	for _, r := range out {
		cmd := fsapi.Command{Operation: fsapi.Forget, Object: r.id, Count: 1}
		switch {
		case r.handle != 0:
			cmd = fsapi.Command{Operation: fsapi.Release, Handle: r.handle, Generation: r.gen}
		case r.reap:
			cmd = fsapi.Command{Operation: fsapi.Reap, Object: r.id}
		}
		if _, err := s.do(ctx, r.cred, cmd); err != nil && !r.reap {
			s.leaked.Add(1)
		}
	}
}

// keepRef keeps the lookup reference a call acquired for id (found under
// name in dir), or forgets it at once when the table does not keep it.
func (s *Server) keepRef(ctx context.Context, cred fsapi.Cred, id, dir fsapi.ObjectID, name string) error {
	s.sawEntry(id, dir, name)
	extra, evicted := s.refs.keep(cred, id, nameKey{dir: dir, name: name})
	s.releaseAll(ctx, evicted)
	if !extra {
		return nil
	}
	_, err := s.do(ctx, cred, fsapi.Command{Operation: fsapi.Forget, Object: id, Count: 1})
	return err
}

// checkUnlinked drops the held reference of id when id has no names left.
func (s *Server) checkUnlinked(ctx context.Context, cred fsapi.Cred, id fsapi.ObjectID) {
	res, err := s.do(ctx, cred, fsapi.Command{Operation: fsapi.Getattr, Object: id})
	if err == nil && (res.Attr == nil || res.Attr.Nlink != 0) {
		return
	}
	if err != nil && objectStatus(err) != nfs3ErrStale && objectStatus(err) != nfs3ErrNoEnt {
		return // unknown: the idle rule drops it later
	}
	s.releaseAll(ctx, s.refs.unlinked(id))
}

// expireIdle drops idle references under the authority, as a call would.
// It does nothing while the authority is not held.
func (s *Server) expireIdle() {
	if _, ok := s.auth.admit(nil); !ok {
		return
	}
	defer s.auth.done()
	s.releaseAll(context.Background(), s.refs.expire())
}

// idleLoop expires idle references until Close.
func (s *Server) idleLoop() {
	defer s.wg.Done()
	tick := time.NewTicker(min(max(s.c.IdleRelease/4, time.Second), 30*time.Second))
	defer tick.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-tick.C:
			s.expireIdle()
		}
	}
}
