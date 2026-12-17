package nfsfront

import (
	"context"
	"encoding/binary"
	"errors"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// NFS2 (task 555) status codes beyond the NFS1 table (RFC 1813 section 2.6).
const (
	nfs3ErrFBig      = 27
	nfs3ErrNotSync   = 10002
	nfs3ErrBadCookie = 10003
	nfs3ErrTooSmall  = 10005
)

// pathLimit is the longest symlink text the service stores. pathDecodeLimit
// admits longer text into decoding so the reply is NAMETOOLONG, not garbage.
const (
	pathLimit       = 4096
	pathDecodeLimit = 2 * pathLimit
)

// namespace dispatches the NFS2 procedures. handled is false for procedures
// that stay unsupported (MKNOD); ok is false for undecodable arguments.
func (s *Server) namespace(ctx context.Context, c *call, e *encoder) (handled, ok bool) {
	switch c.proc {
	case procSetattr:
		return true, s.setattr(ctx, c, e)
	case procReadlink:
		return true, s.readlink(ctx, c, e)
	case procMkdir:
		return true, s.mkdir(ctx, c, e)
	case procSymlink:
		return true, s.symlink(ctx, c, e)
	case procRemove:
		return true, s.remove(ctx, c, e, fsapi.Unlink)
	case procRmdir:
		return true, s.remove(ctx, c, e, fsapi.Rmdir)
	case procRename:
		return true, s.rename(ctx, c, e)
	case procLink:
		return true, s.link(ctx, c, e)
	case procReaddir:
		return true, s.readdir(ctx, c, e, false)
	case procReaddirplus:
		return true, s.readdir(ctx, c, e, true)
	}
	return false, true
}

// LeakedReferences counts service references this front end failed to drop
// after a successful CREATE, MKDIR or SYMLINK (see settle).
func (s *Server) LeakedReferences() uint64 { return s.leaked.Load() }

// settle drops the open handle (if any) and the lookup reference that a
// successful creation acquired. The object exists by then, so a failed drop
// does not turn the reply into an error: an error would make a GUARDED retry
// or a retried MKDIR see EXIST for an object this very call made. The
// reference is counted as leaked instead. One exception: when the service
// answers that it is not serving (JUKEBOX), no success is sent under that
// answer; the client retries, and only a GUARDED retry then sees EXIST.
func (s *Server) settle(ctx context.Context, cred fsapi.Cred, h fsapi.OpenHandle, gen fsapi.UUID, obj fsapi.ObjectID) uint32 {
	var err error
	if h != 0 {
		_, err = s.do(ctx, cred, fsapi.Command{Operation: fsapi.Release, Handle: h, Generation: gen})
	}
	if _, ferr := s.do(ctx, cred, fsapi.Command{Operation: fsapi.Forget, Object: obj, Count: 1}); err == nil {
		err = ferr
	}
	if err == nil {
		return nfs3OK
	}
	s.leaked.Add(1)
	if statusOf(err) == nfs3ErrJukebox {
		return nfs3ErrJukebox
	}
	return nfs3OK
}

// createExclusive runs an EXCLUSIVE CREATE (RFC 1813 section 3.3.8). The
// verifier is stored in the new file's atime and mtime seconds, as knfsd
// does; a retry that finds the name with the same verifier succeeds. The
// client then sets the real mode and times with SETATTR. If storing the
// verifier fails, the file stays with mode 0600 and a retry sees EXIST.
func (s *Server) createExclusive(ctx context.Context, cred fsapi.Cred, dir fsapi.ObjectID, name string, verf [8]byte) (*fsapi.Attr, uint32) {
	at := fsapi.Timestamp{Seconds: int64(binary.BigEndian.Uint32(verf[:4]))}
	mt := fsapi.Timestamp{Seconds: int64(binary.BigEndian.Uint32(verf[4:]))}
	flags := fsapi.OpenFlags{Access: fsapi.ReadOnly, Create: true, Exclusive: true}
	res, err := s.do(ctx, cred, fsapi.Command{Operation: fsapi.Create, Parent: dir, Name: name, Mode: 0o600, Flags: flags})
	if errors.Is(err, fsapi.Exists) {
		return s.exclusiveRetry(ctx, cred, dir, name, at, mt)
	}
	if err == nil && res.Attr == nil {
		err = fsapi.IO
	}
	if err != nil {
		return nil, statusOf(err)
	}
	set, serr := s.do(ctx, cred, fsapi.Command{Operation: fsapi.Setattr, Object: res.Attr.Object, Attributes: fsapi.Attributes{Atime: &at, Mtime: &mt}})
	if serr == nil && set.Attr == nil {
		serr = fsapi.IO
	}
	if st := s.settle(ctx, cred, res.Handle, res.Generation, res.Attr.Object); st != nfs3OK {
		return nil, st
	}
	if serr != nil {
		return nil, statusOf(serr)
	}
	return set.Attr, nfs3OK
}

// exclusiveRetry answers an EXCLUSIVE CREATE whose name exists: success only
// for a regular file that carries this call's verifier.
func (s *Server) exclusiveRetry(ctx context.Context, cred fsapi.Cred, dir fsapi.ObjectID, name string, at, mt fsapi.Timestamp) (*fsapi.Attr, uint32) {
	res, err := s.do(ctx, cred, fsapi.Command{Operation: fsapi.Lookup, Parent: dir, Name: name})
	if err == nil && res.Attr == nil {
		err = fsapi.IO
	}
	if err != nil {
		return nil, statusOf(err)
	}
	if st := s.settle(ctx, cred, 0, fsapi.UUID{}, res.Attr.Object); st != nfs3OK {
		return nil, st
	}
	a := res.Attr
	if a.Kind != fsapi.Regular || a.Atime != at || a.Mtime != mt {
		return nil, nfs3ErrExist
	}
	return a, nfs3OK
}

// dirop reads diropargs3. bad reports a malformed or foreign handle.
func (s *Server) dirop(d *decoder) (dir fsapi.ObjectID, name string, bad bool) {
	dir, bad = s.fileHandle(d)
	return dir, string(d.opaque(nameDecodeLimit)), bad
}

// created answers MKDIR or SYMLINK from a creation result: post_op_fh3,
// post_op_attr and the parent's wcc_data. The lookup reference is dropped.
func (s *Server) created(ctx context.Context, c *call, e *encoder, dir fsapi.ObjectID, res fsapi.Result, err error) {
	if err == nil && res.Attr == nil {
		err = fsapi.IO
	}
	status := statusOf(err)
	if err == nil {
		status = s.settle(ctx, c.cred, 0, fsapi.UUID{}, res.Attr.Object)
	}
	e.uint32(status)
	if status == nfs3OK {
		e.bool(true)
		e.opaque(encodeHandle(res.Attr.Object))
		e.bool(true)
		s.fattr(e, res.Attr)
	}
	s.wcc(ctx, e, c.cred, dir)
}

func (s *Server) mkdir(ctx context.Context, c *call, e *encoder) bool {
	dir, name, bad := s.dirop(c.args)
	attrs := readSattr(c.args)
	if c.args.err != nil {
		return false
	}
	if bad {
		fail(e, c.proc, nfs3ErrBadHandle)
		return true
	}
	if attrs.invalid || attrs.size != nil {
		fail(e, c.proc, nfs3ErrInval)
		return true
	}
	mode := uint16(0o755) // the client applies its umask and sends the mode
	if attrs.mode != nil {
		mode = uint16(*attrs.mode & 0o7777)
	}
	res, err := s.do(ctx, c.cred, fsapi.Command{Operation: fsapi.Mkdir, Parent: dir, Name: name, Mode: mode})
	s.created(ctx, c, e, dir, res, err)
	return true
}

// symlink stores the text byte for byte. Symlink attributes are ignored:
// a symlink's mode carries no meaning and its owner is the caller.
func (s *Server) symlink(ctx context.Context, c *call, e *encoder) bool {
	dir, name, bad := s.dirop(c.args)
	attrs := readSattr(c.args)
	text := c.args.opaque(pathDecodeLimit)
	if c.args.err != nil {
		return false
	}
	if bad {
		fail(e, c.proc, nfs3ErrBadHandle)
		return true
	}
	if attrs.invalid {
		fail(e, c.proc, nfs3ErrInval)
		return true
	}
	if len(text) > pathLimit {
		fail(e, c.proc, nfs3ErrNameLong)
		return true
	}
	res, err := s.do(ctx, c.cred, fsapi.Command{Operation: fsapi.SymlinkOp, Parent: dir, Name: name, Data: text})
	s.created(ctx, c, e, dir, res, err)
	return true
}

func (s *Server) readlink(ctx context.Context, c *call, e *encoder) bool {
	id, bad := s.fileHandle(c.args)
	if c.args.err != nil {
		return false
	}
	if bad {
		fail(e, c.proc, nfs3ErrBadHandle)
		return true
	}
	res, err := s.do(ctx, c.cred, fsapi.Command{Operation: fsapi.Readlink, Object: id})
	if err != nil {
		e.uint32(objectStatus(err))
		s.postAttr(ctx, e, c.cred, id)
		return true
	}
	e.uint32(nfs3OK)
	s.postAttr(ctx, e, c.cred, id)
	e.opaque(res.Data)
	return true
}

// remove answers REMOVE (Unlink) and RMDIR (Rmdir). The service checks the
// directory's write and search permission and the sticky bit.
func (s *Server) remove(ctx context.Context, c *call, e *encoder, op fsapi.Operation) bool {
	dir, name, bad := s.dirop(c.args)
	if c.args.err != nil {
		return false
	}
	if bad {
		fail(e, c.proc, nfs3ErrBadHandle)
		return true
	}
	_, err := s.do(ctx, c.cred, fsapi.Command{Operation: op, Parent: dir, Name: name})
	e.uint32(statusOf(err))
	s.wcc(ctx, e, c.cred, dir)
	return true
}

// rename is one atomic same-volume service RenameOp. Handles always name
// this volume, so EXDEV cannot arise from the front end.
func (s *Server) rename(ctx context.Context, c *call, e *encoder) bool {
	from, oldName, badFrom := s.dirop(c.args)
	to, newName, badTo := s.dirop(c.args)
	if c.args.err != nil {
		return false
	}
	if badFrom || badTo {
		fail(e, c.proc, nfs3ErrBadHandle)
		return true
	}
	_, err := s.do(ctx, c.cred, fsapi.Command{Operation: fsapi.RenameOp, Parent: from, Name: oldName, Destination: to, DestinationMount: s.c.Volume, NewName: newName})
	e.uint32(statusOf(err))
	s.wcc(ctx, e, c.cred, from)
	s.wcc(ctx, e, c.cred, to)
	return true
}

// link adds a name for a regular file. LinkOp acquires no lookup reference.
func (s *Server) link(ctx context.Context, c *call, e *encoder) bool {
	id, badFile := s.fileHandle(c.args)
	dir, name, badDir := s.dirop(c.args)
	if c.args.err != nil {
		return false
	}
	if badFile || badDir {
		fail(e, c.proc, nfs3ErrBadHandle)
		return true
	}
	_, err := s.do(ctx, c.cred, fsapi.Command{Operation: fsapi.LinkOp, Object: id, Destination: dir, DestinationMount: s.c.Volume, NewName: name})
	e.uint32(statusOf(err))
	s.postAttr(ctx, e, c.cred, id)
	s.wcc(ctx, e, c.cred, dir)
	return true
}
