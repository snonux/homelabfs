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
//     edge; otherwise that directory is read again. Edges up to the view's
//     directory prove the object.
//   - When an edge is missing or gone (after a restart, a rename, another
//     hard link) the subtree is searched. "Not found" is believed only if no
//     directory read changed meanwhile.
//
// It uses GETATTR and READDIR only, never LOOKUP: these take no service
// reference, so a check journals no pin. A call with a handle from outside
// the view costs one search of the subtree, bounded by the volume's object
// limit. The checks run as uid 0, because the caller may lack permission on
// an ancestor; the call itself runs with the caller's credentials.
//
// The check and the call are separate service commands. A rename through
// another view between them takes effect after the call, as if the call had
// come first.

const (
	// maxEdges bounds the remembered edges; without one the search runs.
	maxEdges = 1 << 16
	// maxClimb bounds one walk over remembered edges, which concurrent
	// renames could tie into a loop.
	maxClimb = 1 << 12
	// confineTries bounds how often a changing subtree is searched within
	// one call; then the client is asked to retry (JUKEBOX).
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

// inside returns nil if id is the view's directory or below it.
func (s *Server) inside(ctx context.Context, id fsapi.ObjectID) error {
	a, err := s.attr(ctx, fsapi.Cred{}, id)
	if err != nil {
		return err // also Stale for an object without names
	}
	if id == s.c.View.Subtree {
		if a.Kind != fsapi.Directory {
			return fsapi.Stale
		}
		return nil
	}
	if ok, err := s.climb(ctx, id); ok || err != nil {
		return err
	}
	return s.search(ctx, id)
}

// climb proves id over remembered edges. ok is false when one is missing or
// gone.
func (s *Server) climb(ctx context.Context, id fsapi.ObjectID) (ok bool, err error) {
	for range maxClimb {
		if id == s.c.View.Subtree {
			return true, nil
		}
		e, known := s.edges.get(id)
		if !known {
			return false, nil
		}
		revision, err := s.revision(ctx, e.dir)
		if err != nil {
			return false, gone(err)
		}
		if revision != e.revision {
			found := false
			_, err := s.scanDir(ctx, e.dir, func(ent fsapi.DirEntry) bool {
				found = ent.Object == id
				return !found
			})
			if err != nil || !found {
				return false, gone(err)
			}
		}
		id = e.dir
	}
	return false, nil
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
// way. It returns Stale only when nothing it read changed meanwhile, or when
// the view's directory itself is gone.
func (s *Server) search(ctx context.Context, id fsapi.ObjectID) error {
	for range confineTries {
		if _, err := s.revision(ctx, s.c.View.Subtree); err != nil {
			return err
		}
		found, settled, err := s.searchOnce(ctx, id)
		switch {
		case found || err != nil:
			return err
		case settled:
			return fsapi.Stale
		}
	}
	return fsapi.Unavailable
}

func (s *Server) searchOnce(ctx context.Context, id fsapi.ObjectID) (found, settled bool, err error) {
	read := map[fsapi.ObjectID]uint64{}
	for queue := []fsapi.ObjectID{s.c.View.Subtree}; len(queue) > 0; queue = queue[1:] {
		dir := queue[0]
		if _, again := read[dir]; again {
			continue
		}
		revision, err := s.scanDir(ctx, dir, func(ent fsapi.DirEntry) bool {
			found = found || ent.Object == id
			if ent.Kind == fsapi.Directory {
				queue = append(queue, ent.Object)
			}
			return !found
		})
		if found {
			return true, false, nil
		}
		if err != nil {
			// Removed or changed since its entry was read: search again.
			return false, false, gone(err)
		}
		read[dir] = revision
	}
	for dir, before := range read {
		now, err := s.revision(ctx, dir)
		if err != nil || now != before {
			return false, false, gone(err)
		}
	}
	return false, true, nil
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
