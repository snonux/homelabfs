package nfsfront

import (
	"context"
	"strings"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// objectCall serves only the M1 procedures. The volume is fresh and has
// no unlink, rename, subtree, held reference or open-handle path. Each
// call, including all its reads and barriers, must run under one external
// observation gate until the client acknowledges the reply.
func (s *Server) objectCall(ctx context.Context, c *call) []byte {
	switch c.proc {
	case procGetattr, procLookup, procCreate, procRead, procWrite, procCommit:
	default:
		return refused(c, nfs3ErrNotSupp)
	}
	id, bad := s.fileHandle(c.args)
	switch {
	case c.args.err != nil:
		return accepted(c.xid, acceptGarbageArgs).b
	case bad:
		return refused(c, nfs3ErrBadHandle)
	case id.Home != s.c.Volume:
		return refused(c, nfs3ErrStale)
	}
	switch c.proc {
	case procLookup, procCreate:
		return s.objectName(ctx, c, id)
	case procGetattr:
		if len(c.args.b) != 0 {
			return accepted(c.xid, acceptGarbageArgs).b
		}
		a, err := s.objectAttr(ctx, c, id)
		if err != nil {
			return refused(c, objectStatus(err))
		}
		e := accepted(c.xid, acceptSuccess)
		e.uint32(nfs3OK)
		s.fattr(e, a)
		return e.b
	default:
		return s.objectIO(ctx, c, id)
	}
}

func (s *Server) objectDo(ctx context.Context, c *call, cmd fsapi.Command) (fsapi.Result, error) {
	if rpc, ok := ctx.Value(objectKey{}).(*objectObservation); ok {
		if err := ctx.Err(); err != nil {
			return fsapi.Result{}, err
		}
		rpc.dispatched = true
	}
	r, err := s.do(ctx, c.cred, cmd)
	if err == nil && (r.Handle != 0 || r.Generation.Valid()) {
		return fsapi.Result{}, fsapi.IO
	}
	return r, err
}

func (s *Server) objectAttr(ctx context.Context, c *call, id fsapi.ObjectID) (*fsapi.Attr, error) {
	r, err := s.objectDo(ctx, c, fsapi.Command{Operation: fsapi.Getattr, Object: id})
	if err != nil {
		return nil, err
	}
	if r.Attr == nil || r.Attr.Object != id {
		return nil, fsapi.IO
	}
	return r.Attr, liveAttr(r.Attr)
}

// A submitted mutation may already have taken effect when its answer is
// lost. Never invite a second submission with JUKEBOX.
func mutationStatus(err error) uint32 {
	if status := objectStatus(err); status != nfs3ErrJukebox {
		return status
	}
	return nfs3ErrIO
}

// objectName does not preflight the parent. On a fresh volume the first
// guarded CREATE itself establishes the first published cut for GETATTR.
func (s *Server) objectName(ctx context.Context, c *call, dir fsapi.ObjectID) []byte {
	name := string(c.args.opaque(nameDecodeLimit))
	switch {
	case c.args.err != nil:
		return accepted(c.xid, acceptGarbageArgs).b
	case len(name) > nameLimit:
		return refused(c, nfs3ErrNameLong)
	case name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\x00"):
		return refused(c, nfs3ErrInval)
	}
	cmd := fsapi.Command{Operation: fsapi.Lookup, Parent: dir, Name: name, Unreferenced: true}
	if c.proc == procCreate {
		mode, status := guardedMode(c.args)
		if status != nfs3OK {
			return refused(c, status)
		}
		cmd = fsapi.Command{Operation: fsapi.Create, Parent: dir, Name: name, Mode: mode,
			Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}}
	}
	if c.args.err != nil || len(c.args.b) != 0 {
		return accepted(c.xid, acceptGarbageArgs).b
	}
	r, err := s.objectDo(ctx, c, cmd)
	if err != nil {
		if c.proc == procCreate {
			return refused(c, mutationStatus(err))
		}
		return refused(c, statusOf(err))
	}
	if r.Attr == nil || r.Attr.Object.Home != s.c.Volume || liveAttr(r.Attr) != nil || r.Attr.Object == dir {
		return refused(c, nfs3ErrIO)
	}
	if c.proc == procCreate {
		if r.Attr.Kind != fsapi.Regular || r.Attr.Size != 0 || s.objectSync(ctx, c, dir, fsapi.DirectoryDurability) != nil {
			return refused(c, nfs3ErrIO)
		}
	}
	return s.objectNamed(c, r.Attr)
}

func guardedMode(d *decoder) (uint16, uint32) {
	if how := d.uint32(); d.err == nil && how != createGuarded {
		return 0, nfs3ErrNotSupp
	}
	a := readSattr(d)
	if a.invalid || a.uid != nil || a.gid != nil || a.size != nil || a.atime.how != 0 || a.mtime.how != 0 {
		return 0, nfs3ErrNotSupp
	}
	if a.mode == nil {
		return 0o600, nfs3OK
	}
	if *a.mode > 0o7777 {
		return 0, nfs3ErrInval
	}
	return uint16(*a.mode), nfs3OK
}

func (s *Server) objectNamed(c *call, a *fsapi.Attr) []byte {
	e := accepted(c.xid, acceptSuccess)
	e.uint32(nfs3OK)
	if c.proc == procCreate {
		e.bool(true) // post_op_fh3
	}
	e.opaque(encodeHandle(a.Object))
	e.bool(true)
	s.fattr(e, a)
	if c.proc == procCreate {
		e.bool(false) // no pre-operation directory attributes
	}
	e.bool(false) // no post-operation directory attributes
	return e.b
}

func (s *Server) objectIO(ctx context.Context, c *call, id fsapi.ObjectID) []byte {
	off, count := int64(c.args.uint64()), int64(c.args.uint32())
	var data []byte
	var stable uint32
	if c.proc == procWrite {
		stable = c.args.uint32()
		data = c.args.opaque(s.c.IOBytes)
	}
	switch {
	case c.args.err != nil || len(c.args.b) != 0:
		return accepted(c.xid, acceptGarbageArgs).b
	case fsapi.ValidateRange(off, count) != nil || stable > stableFileSync:
		return refused(c, nfs3ErrInval)
	case c.proc == procWrite && (count == 0 || count != int64(len(data))):
		return refused(c, nfs3ErrInval)
	}
	a, err := s.objectAttr(ctx, c, id)
	if err != nil {
		return refused(c, objectStatus(err))
	}
	if a.Kind != fsapi.Regular {
		return refused(c, nfs3ErrInval)
	}
	if c.proc == procRead {
		return s.objectRead(ctx, c, a, off, min(count, int64(s.c.IOBytes)))
	}
	if c.proc == procWrite {
		r, err := s.objectDo(ctx, c, fsapi.Command{Operation: fsapi.Write, Object: id, Offset: off, Data: data})
		if err != nil {
			return refused(c, mutationStatus(err))
		}
		if r.Count != count || r.Attr != nil && (r.Attr.Object != id || r.Attr.Kind != fsapi.Regular || r.Attr.Size < off+count || liveAttr(r.Attr) != nil) {
			return refused(c, nfs3ErrIO)
		}
	}
	// COMMIT conservatively covers the whole file, regardless of range.
	if s.objectSync(ctx, c, id, fsapi.FileDurability) != nil {
		return refused(c, nfs3ErrIO)
	}
	return s.objectStable(c, uint32(count))
}

func (s *Server) objectSync(ctx context.Context, c *call, id fsapi.ObjectID, kind fsapi.DurabilityRequest) error {
	_, err := s.objectDo(ctx, c, fsapi.Command{Operation: fsapi.Sync, Object: id, Durability: kind})
	return err
}

func (s *Server) objectStable(c *call, count uint32) []byte {
	e := accepted(c.xid, acceptSuccess)
	e.uint32(nfs3OK)
	e.bool(false) // omit both optional WCC attributes
	e.bool(false)
	if c.proc == procWrite {
		e.uint32(count)
		e.uint32(stableFileSync)
	}
	e.fixed(s.verifier[:])
	return e.b
}

func (s *Server) objectRead(ctx context.Context, c *call, a *fsapi.Attr, off, count int64) []byte {
	r, err := s.objectDo(ctx, c, fsapi.Command{Operation: fsapi.Read, Object: a.Object, Offset: off, Size: count})
	if err != nil {
		return refused(c, objectStatus(err))
	}
	if r.Count != int64(len(r.Data)) || r.Count > count || r.Count > max(0, a.Size-off) {
		return refused(c, nfs3ErrIO)
	}
	e := accepted(c.xid, acceptSuccess)
	e.uint32(nfs3OK)
	e.bool(true)
	s.fattr(e, a)
	e.uint32(uint32(r.Count))
	e.bool(off+r.Count >= a.Size)
	e.opaque(r.Data)
	return e.b
}
