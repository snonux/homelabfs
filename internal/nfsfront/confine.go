package nfsfront

import (
	"context"
	"sync"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Subtree check (task oa5). A handle carries an object identity only, so it
// says nothing about where the object is, and it must stay valid across
// renames and restarts. The server therefore proves on every call that the
// object is below the view's directory:
//
//   - It remembers one edge per object: the directory it was found in, and
//     that directory's revision. A directory's revision changes with every
//     change of its entries, so an equal revision (one GETATTR) proves the
//     edge; otherwise that directory is read again.
//   - When an edge is missing or gone (after a restart, a rename, another
//     hard link) the subtree is searched.
//   - Edges are read one after the other, so each alone proves nothing about
//     the whole path: a second view can move things in between. An answer,
//     "inside" or "not found", is believed only after the revisions of the
//     directories it rests on were compared once more and none had changed.
//     Then all its edges held at one moment during the call. Otherwise the
//     check starts again, and after confineTries the answer is JUKEBOX.
//
// It uses GETATTR and READDIR only, never LOOKUP: these take no service
// reference, so a check journals no pin. A call with a handle from outside
// the view costs one search of the subtree, bounded by the volume's object
// limit. In a ViewSet the search runs under the shared lock (hold), so every
// RENAME, REMOVE and RMDIR of the volume waits for it. "Not found" rests on
// every directory of the subtree, so while others keep changing entries
// anywhere in it, such a call may answer JUKEBOX each time it is repeated,
// without end, and never STALE. That is deliberate: STALE without a proof
// could hit an object that is inside. The checks run as uid 0, because the
// caller may lack permission on an ancestor; the call itself runs with the
// caller's credentials.
//
// What holds, and what does not. The check proves that the object was in the
// view at one moment of the call, not that it still is when the call's own
// service commands run after it. The servers of one ViewSet close that gap
// with a shared lock (hold): no RENAME, REMOVE or RMDIR of any of them runs
// between the check of a call and the last command that makes its reply. The
// gap stays open for a change that does not come through the ViewSet: another
// front end on the same service (FUSE, a Server outside the set) or another
// origin of the volume. If such a change moves the object out of the view in
// that gap, the call still reads or changes the object, outside the view by
// then, once; the next call answers STALE. LOOKUP ".." is checked again after
// it ran (dotdot), so the directory it names was in the view at one moment of
// the call, but its attributes in the reply may be from another moment.

const (
	// maxEdges bounds the remembered edges; without one the search runs.
	maxEdges = 1 << 16
	// maxClimb bounds one walk over remembered edges, which concurrent
	// renames could tie into a loop.
	maxClimb = 1 << 12
	// confineTries bounds how often one check starts again because the
	// directories it read changed; then the client is asked to retry
	// (JUKEBOX).
	confineTries = 4
)

// edge is the directory an object was seen in. Revision 0 is unproven.
type edge struct {
	dir      fsapi.ObjectID
	revision uint64
}

// edgeTable is a bounded map. Its zero value is ready to use.
type edgeTable struct {
	mu sync.Mutex
	m  map[fsapi.ObjectID]edge
}

func (t *edgeTable) get(id fsapi.ObjectID) (edge, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	e, ok := t.m[id]
	return e, ok
}

func (t *edgeTable) set(id fsapi.ObjectID, e edge) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.m == nil {
		t.m = make(map[fsapi.ObjectID]edge)
	}
	if _, ok := t.m[id]; !ok && len(t.m) >= maxEdges {
		for old := range t.m {
			delete(t.m, old) // any one: a lost edge only costs a search
			break
		}
	}
	t.m[id] = e
}

// sawEntry remembers where a LOOKUP or a creating call found id, unproven:
// the first check reads only that directory.
func (s *Server) sawEntry(id, dir fsapi.ObjectID, name string) {
	if !s.c.View.confined() || name == "." || name == ".." {
		return
	}
	if e, ok := s.edges.get(id); !ok || e.dir != dir {
		s.edges.set(id, edge{dir: dir})
	}
}

// confine checks every handle in the arguments of c. An error is the
// call's answer: Stale for an object outside the view.
func (s *Server) confine(ctx context.Context, ids []fsapi.ObjectID) error {
	if !s.c.View.confined() {
		return nil
	}
	for _, id := range ids {
		if err := s.inside(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

// hold keeps the namespace changes of the other views of a ViewSet out of a
// confined call, from its check to its reply, and the other way round. A
// server outside a ViewSet has no lock. The service runs one command at a
// time anyway, so waiting here costs little.
func (s *Server) hold(proc uint32) (release func()) {
	switch {
	case s.moves == nil:
	case proc == procRename || proc == procRemove || proc == procRmdir:
		s.moves.Lock()
		return s.moves.Unlock
	case s.c.View.confined():
		s.moves.RLock()
		return s.moves.RUnlock
	}
	return func() {}
}

// step is a directory a proof rests on, at the revision it was read.
type step struct {
	dir      fsapi.ObjectID
	revision uint64
}

// inside returns nil if id is the view's directory or was below it at one
// moment since the call to inside.
func (s *Server) inside(ctx context.Context, id fsapi.ObjectID) error {
	_, err := s.locate(ctx, id)
	return err
}

// locate is inside, and returns the directory id was in at that moment (the
// view's directory is its own parent).
func (s *Server) locate(ctx context.Context, id fsapi.ObjectID) (parent fsapi.ObjectID, err error) {
	a, err := s.attr(ctx, fsapi.Cred{}, id)
	if err != nil {
		return parent, err // also Stale for an object without names
	}
	if id == s.c.View.Subtree {
		if a.Kind != fsapi.Directory {
			return parent, fsapi.Stale
		}
		return id, nil
	}
	for range confineTries {
		found := true
		path, err := s.climb(ctx, id)
		if err == nil && path == nil {
			path, found, err = s.search(ctx, id)
		}
		if err != nil {
			return parent, err
		}
		same, err := s.unchanged(ctx, path)
		switch {
		case err != nil:
			return parent, err
		case same && found:
			return path[0].dir, nil
		case same:
			return parent, fsapi.Stale
		}
	}
	return parent, fsapi.Unavailable
}

// unchanged reports that every directory still has the revision it was read
// at, so all of them had it together. Nothing read proves nothing.
func (s *Server) unchanged(ctx context.Context, path []step) (bool, error) {
	for _, p := range path {
		now, err := s.revision(ctx, p.dir)
		if err != nil || now != p.revision {
			return false, gone(err)
		}
	}
	return len(path) > 0, nil
}

// dotdot checks the result of LOOKUP ".." in dir: Stale if dir is no longer
// in the view, Unavailable (the client asks again) if it is, but in another
// directory than parent.
func (s *Server) dotdot(ctx context.Context, dir, parent fsapi.ObjectID) error {
	now, err := s.locate(ctx, dir)
	if err == nil && now != parent {
		err = fsapi.Unavailable
	}
	return err
}

// climb follows remembered edges from id to the view's directory and returns
// the directories passed, id's own first; nil when an edge is missing or
// gone. The caller confirms the path with unchanged.
func (s *Server) climb(ctx context.Context, id fsapi.ObjectID) (path []step, err error) {
	for range maxClimb {
		e, known := s.edges.get(id)
		if !known {
			return nil, nil
		}
		revision, err := s.revision(ctx, e.dir)
		if err != nil {
			return nil, gone(err)
		}
		if revision != e.revision {
			found := false
			revision, err = s.scanDir(ctx, e.dir, func(ent fsapi.DirEntry) bool {
				found = ent.Object == id
				return !found
			})
			if err != nil || !found {
				return nil, gone(err)
			}
		}
		path = append(path, step{dir: e.dir, revision: revision})
		if id = e.dir; id == s.c.View.Subtree {
			return path, nil
		}
	}
	return nil, nil
}

// gone turns the error of a directory that no longer exists, or that changed
// while it was read, into nil: nothing is proven, but the check did not fail.
func gone(err error) error {
	if err != nil && objectStatus(err) == nfs3ErrStale {
		return nil
	}
	return err
}

func (s *Server) revision(ctx context.Context, dir fsapi.ObjectID) (uint64, error) {
	a, err := s.attr(ctx, fsapi.Cred{}, dir)
	if err != nil {
		return 0, err
	}
	return a.Revision, nil
}

// search looks for id in the whole subtree and remembers every edge on the
// way. It returns the path to id as climb does or, when id is not there,
// every directory read; nil when a directory went away or changed while it
// was read. The caller confirms either with unchanged. The error is Stale
// when the view's directory itself is gone.
func (s *Server) search(ctx context.Context, id fsapi.ObjectID) (path []step, found bool, err error) {
	if _, err := s.revision(ctx, s.c.View.Subtree); err != nil {
		return nil, false, err
	}
	var read []step
	from := map[fsapi.ObjectID]int{s.c.View.Subtree: -1} // index in read of the directory it was seen in
	for queue := []fsapi.ObjectID{s.c.View.Subtree}; len(queue) > 0; queue = queue[1:] {
		dir := queue[0]
		revision, err := s.scanDir(ctx, dir, func(ent fsapi.DirEntry) bool {
			found = ent.Object == id
			if _, seen := from[ent.Object]; ent.Kind == fsapi.Directory && !seen {
				from[ent.Object] = len(read)
				queue = append(queue, ent.Object)
			}
			return !found
		})
		if err != nil {
			return nil, false, gone(err)
		}
		read = append(read, step{dir: dir, revision: revision})
		if found {
			for i := len(read) - 1; i >= 0; i = from[read[i].dir] {
				path = append(path, read[i])
			}
			return path, true, nil
		}
	}
	return read, false, nil
}

// scanDir reads dir at one revision, which it returns, remembers each
// entry's edge and calls visit until it returns false. When dir changes
// between two pages the answer is Stale, and the search starts again.
func (s *Server) scanDir(ctx context.Context, dir fsapi.ObjectID, visit func(fsapi.DirEntry) bool) (uint64, error) {
	cmd := fsapi.Command{Operation: fsapi.Readdir, Object: dir, Limit: maxPageEntries}
	for {
		res, err := s.do(ctx, fsapi.Cred{}, cmd)
		if err != nil {
			return 0, err
		}
		for _, ent := range res.Entries {
			s.edges.set(ent.Object, edge{dir: dir, revision: res.DirectoryRevision})
			if !visit(ent) {
				return res.DirectoryRevision, nil
			}
		}
		if len(res.Entries) < maxPageEntries {
			return res.DirectoryRevision, nil
		}
		cmd.After, cmd.DirectoryRevision, cmd.Generation = res.Entries[len(res.Entries)-1].Name, res.DirectoryRevision, res.Generation
	}
}
