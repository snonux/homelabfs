package nfsfront

import (
	"context"
	"errors"
	"sync"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// READDIR and READDIRPLUS (RFC 1813 sections 3.3.16 and 3.3.17).
//
// The service pages a directory by name (After) at one directory revision.
// An NFS cookie is 64 bits and cannot carry a name, so the front end keeps a
// bounded table from cookie to (directory, name). Cookies are numbered per
// server instance and the cookie verifier is the instance's write verifier:
// a cookie from an earlier instance, or one evicted from the table, answers
// BAD_COOKIE. For an evicted cookie a Linux client most likely ends the
// listing short without an error (known limit, docs/NFS2-result.md
// section 5). When the directory
// changed since a cookie was issued, the listing resumes after the same name
// at the current revision: entries added or removed meanwhile may or may not
// appear, which POSIX allows, but no entry appears twice. "." and ".." are
// not listed (the service synthesizes no dot entries, as with FUSE).

// fattrSize is the XDR size of fattr3.
const fattrSize = 84

// They are variables only so tests can force a full service page and an
// eviction without listing thousands of entries (task q55, N1 and N2);
// nothing else writes them.
var (
	// maxCookies bounds the cookie table (names are at most 255 bytes, so
	// the table holds at most about 5 MiB). Eviction is global FIFO: one
	// listing can evict a cookie another listing still holds, which then
	// answers BAD_COOKIE (never another listing's entry: cookie numbers are
	// not reused within a server instance).
	maxCookies = 1 << 14
	// maxPageEntries is the service's largest Readdir page.
	maxPageEntries = 1024
)

type cookieEntry struct {
	dir      fsapi.ObjectID
	name     string
	revision uint64
	gen      fsapi.UUID
}

// cookieTable is a bounded FIFO map. Its zero value is ready to use.
type cookieTable struct {
	mu    sync.Mutex
	next  uint64
	m     map[uint64]cookieEntry
	order []uint64
	head  int
}

func (t *cookieTable) add(ent cookieEntry) uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.m == nil {
		t.m = make(map[uint64]cookieEntry)
	}
	t.next++
	c := t.next
	if len(t.order) < maxCookies {
		t.order = append(t.order, c)
	} else {
		delete(t.m, t.order[t.head])
		t.order[t.head] = c
		t.head = (t.head + 1) % maxCookies
	}
	t.m[c] = ent
	return c
}

func (t *cookieTable) get(c uint64) (cookieEntry, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	ent, ok := t.m[c]
	return ent, ok
}

func (s *Server) readdir(ctx context.Context, c *call, e *encoder, plus bool) bool {
	dir, bad := s.fileHandle(c.args)
	cookie := c.args.uint64()
	var verf [8]byte
	copy(verf[:], c.args.fixed(8))
	if plus {
		c.args.uint32() // dircount: a hint; maxcount bounds the reply
	}
	maxcount := c.args.uint32()
	if c.args.err != nil {
		return false
	}
	if bad {
		fail(e, c.proc, nfs3ErrBadHandle)
		return true
	}
	// The reply never exceeds one I/O payload, whatever the client asks.
	maxcount = min(maxcount, uint32(s.c.IOBytes))
	minEntry := s.entrySize("", plus)
	limit := min(int(max(maxcount/uint32(minEntry), 1)), maxPageEntries)
	res, status := s.readdirPage(ctx, c.cred, dir, cookie, verf, limit)
	if status != nfs3OK {
		e.uint32(status)
		s.postAttr(ctx, e, c.cred, dir)
		return true
	}
	// resok: status, dir post_op_attr, cookieverf, entries, end of list, eof.
	used := 4 + 4 + fattrSize + 8 + 4 + 4
	body := &encoder{}
	n := 0
	for _, ent := range res.Entries {
		size := s.entrySize(ent.Name, plus)
		if used+size > int(maxcount) {
			break
		}
		used += size
		n++
		if s.c.View.confined() {
			s.edges.set(ent.Object, edge{dir: dir, revision: res.DirectoryRevision})
		}
		s.entry(ctx, c.cred, body, ent, s.cookies.add(cookieEntry{dir: dir, name: ent.Name, revision: res.DirectoryRevision, gen: res.Generation}), plus)
	}
	if n == 0 && len(res.Entries) > 0 {
		e.uint32(nfs3ErrTooSmall)
		s.postAttr(ctx, e, c.cred, dir)
		return true
	}
	e.uint32(nfs3OK)
	if res.Attr != nil {
		e.bool(true)
		s.fattr(e, res.Attr)
	} else {
		s.postAttr(ctx, e, c.cred, dir)
	}
	e.fixed(s.verifier[:])
	e.b = append(e.b, body.b...)
	e.bool(false)
	e.bool(n == len(res.Entries) && len(res.Entries) < limit)
	return true
}

// entrySize is the XDR size of one entry3 or entryplus3, including its
// value_follows discriminant; for READDIRPLUS it counts both attributes and
// the handle as present.
func (s *Server) entrySize(name string, plus bool) int {
	n := 4 + 8 + 4 + len(name) + pad(len(name)) + 8
	if plus {
		n += 4 + fattrSize + 4 + 4 + s.handleBytes()
	}
	return n
}

func (s *Server) entry(ctx context.Context, cred fsapi.Cred, e *encoder, ent fsapi.DirEntry, cookie uint64, plus bool) {
	e.bool(true)
	e.uint64(fileID(ent.Object))
	e.opaque([]byte(ent.Name))
	e.uint64(cookie)
	if !plus {
		return
	}
	// GETATTR needs no permission beyond the directory read the page took.
	s.postAttr(ctx, e, cred, ent.Object)
	e.bool(true)
	e.opaque(s.handleOf(ent.Object))
}

// readdirPage reads one service page. Cookie 0 starts a listing; any other
// cookie must come from this server instance and this directory.
func (s *Server) readdirPage(ctx context.Context, cred fsapi.Cred, dir fsapi.ObjectID, cookie uint64, verf [8]byte, limit int) (fsapi.Result, uint32) {
	cmd := fsapi.Command{Operation: fsapi.Readdir, Object: dir, Limit: limit}
	if cookie != 0 {
		ent, ok := s.cookies.get(cookie)
		if verf != s.verifier || !ok || ent.dir != dir {
			return fsapi.Result{}, nfs3ErrBadCookie
		}
		cmd.After, cmd.DirectoryRevision, cmd.Generation = ent.name, ent.revision, ent.gen
	}
	res, err := s.do(ctx, cred, cmd)
	if cookie != 0 && errors.Is(err, fsapi.Stale) {
		// The directory changed since the cookie: resume after the same
		// name at the current revision.
		var cur fsapi.Result
		cur, err = s.do(ctx, cred, fsapi.Command{Operation: fsapi.Readdir, Object: dir, Limit: 1})
		if err == nil {
			cmd.DirectoryRevision, cmd.Generation = cur.DirectoryRevision, cur.Generation
			res, err = s.do(ctx, cred, cmd)
		}
	}
	if err != nil {
		return fsapi.Result{}, objectStatus(err)
	}
	return res, nfs3OK
}
