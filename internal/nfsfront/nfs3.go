package nfsfront

import (
	"context"
	"encoding/binary"
	"errors"
	"math"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// NFSv3 procedures (RFC 1813 section 3).
const (
	procNull        = 0
	procGetattr     = 1
	procSetattr     = 2
	procLookup      = 3
	procAccess      = 4
	procReadlink    = 5
	procRead        = 6
	procWrite       = 7
	procCreate      = 8
	procMkdir       = 9
	procSymlink     = 10
	procMknod       = 11
	procRemove      = 12
	procRmdir       = 13
	procRename      = 14
	procLink        = 15
	procReaddir     = 16
	procReaddirplus = 17
	procFsstat      = 18
	procFsinfo      = 19
	procPathconf    = 20
	procCommit      = 21
)

// failShape is the number of FALSE attribute discriminants an error reply
// carries after the status: 1 for post_op_attr, 2 for wcc_data, 3 for LINK
// and 4 for RENAME. Unimplemented procedures answer NOTSUPP in this shape.
var failShape = [...]int{
	procGetattr: 0, procSetattr: 2, procLookup: 1, procAccess: 1, procReadlink: 1,
	procRead: 1, procWrite: 2, procCreate: 2, procMkdir: 2, procSymlink: 2,
	procMknod: 2, procRemove: 2, procRmdir: 2, procRename: 4, procLink: 3,
	procReaddir: 1, procReaddirplus: 1, procFsstat: 1, procFsinfo: 1,
	procPathconf: 1, procCommit: 2,
}

const (
	stableFileSync = 2

	access3Read    = 0x01
	access3Lookup  = 0x02
	access3Modify  = 0x04
	access3Extend  = 0x08
	access3Delete  = 0x10
	access3Execute = 0x20

	createUnchecked = 0
	createGuarded   = 1
	createExclusive = 2

	fhLimit   = 64
	nameLimit = 255
	// nameDecodeLimit admits longer names into decoding so the service
	// answers NAMETOOLONG instead of the call failing as garbage.
	nameDecodeLimit = 4096
)

func (s *Server) nfs(ctx context.Context, c *call) []byte {
	if c.proc == procNull {
		return accepted(c.xid, acceptSuccess).b
	}
	if c.proc > procCommit {
		return accepted(c.xid, acceptProcUnavail).b
	}
	if c.flavor != authSys {
		return tooWeak(c.xid)
	}
	e := accepted(c.xid, acceptSuccess)
	var ok bool
	switch c.proc {
	case procGetattr:
		ok = s.getattr(ctx, c, e)
	case procLookup:
		ok = s.lookup(ctx, c, e)
	case procAccess:
		ok = s.access(ctx, c, e)
	case procRead:
		ok = s.read(ctx, c, e)
	case procWrite:
		ok = s.write(ctx, c, e)
	case procCreate:
		ok = s.create(ctx, c, e)
	case procCommit:
		ok = s.commit(ctx, c, e)
	case procFsstat:
		ok = s.fsstat(ctx, c, e)
	case procFsinfo:
		ok = s.fsinfo(ctx, c, e)
	case procPathconf:
		ok = s.pathconf(ctx, c, e)
	default:
		var handled bool
		if handled, ok = s.namespace(ctx, c, e); handled {
			break
		}
		fail(e, c.proc, nfs3ErrNotSupp)
		return e.b
	}
	if !ok {
		return accepted(c.xid, acceptGarbageArgs).b
	}
	return e.b
}

func fail(e *encoder, proc, status uint32) {
	e.uint32(status)
	for range failShape[proc] {
		e.bool(false)
	}
}

// do dispatches one command and waits for its completion. The service owns
// an admitted command until it completes, so the wait is not cancelable.
func (s *Server) do(ctx context.Context, cred fsapi.Cred, cmd fsapi.Command) (fsapi.Result, error) {
	cmd.Mount = s.c.Volume
	if err := s.local(cmd); err != nil {
		return fsapi.Result{}, err
	}
	if s.c.View.ReadOnly && !observes(cmd) {
		return fsapi.Result{}, fsapi.ReadOnlyFS
	}
	cmd.Unpinned = s.c.UnpinnedReads && takesReadReference(cmd)
	r := fsapi.NewRequest(cred)
	if err := s.c.Service.Dispatch(ctx, r, cmd); err != nil {
		return fsapi.Result{}, s.final(cmd, err)
	}
	res, err := r.Completion().Wait(context.WithoutCancel(ctx))
	if err != nil {
		return fsapi.Result{}, err
	}
	if res.Code != fsapi.OK {
		return res, s.final(cmd, res.Code)
	}
	return res, nil
}

// takesReadReference reports the commands with which this front end takes a
// reference to read: every lookup that takes one, and an open for reading. An
// open for writing and a create keep their durable pin.
func takesReadReference(cmd fsapi.Command) bool {
	return cmd.Operation == fsapi.Lookup && !cmd.Unreferenced || cmd.Operation == fsapi.Open && cmd.Flags.Access == fsapi.ReadOnly && !cmd.Flags.Truncate
}

// FinalRefuser is implemented by a service that can tell a refusal which
// cannot end by itself (a blocked volume: refused apply, exhausted progress
// or catalog-image allowance) from one that ends by itself (recovery, a cut
// not yet applied). fsservice.Service implements it; Config.FinalRefusal
// carries it (task 765).
type FinalRefuser interface {
	FinalRefusal() (cause fsapi.Errno, final bool)
}

// final turns Unavailable from a service that refuses for good into a final
// error (task 565): JUKEBOX would make the client retry without end and hang
// every process on the mount. A write whose refusal space caused answers
// NoSpace; everything else IO. Other errors, and Unavailable while the
// refusal is not final, pass unchanged (JUKEBOX).
func (s *Server) final(cmd fsapi.Command, err error) error {
	var code fsapi.Errno
	if !errors.As(err, &code) || code != fsapi.Unavailable || s.c.FinalRefusal == nil {
		return err
	}
	cause, final := s.c.FinalRefusal.FinalRefusal()
	if !final {
		return err
	}
	if (cause == fsapi.NoSpace || cause == fsapi.Quota) && writes(cmd) {
		return fsapi.NoSpace
	}
	return fsapi.IO
}

// writes reports a command that stores data: WRITE opens for writing, writes
// and syncs the written handle; SETATTR of the size truncates. COMMIT and
// the directory and metadata commits (durability.go) sync by object, not by
// handle, and answer IO: RFC 1813 lists NFS3ERR_NOSPC for neither COMMIT nor
// REMOVE (task 765).
func writes(cmd fsapi.Command) bool {
	switch cmd.Operation {
	case fsapi.Write, fsapi.Truncate:
		return true
	case fsapi.Sync:
		return cmd.Handle != 0 && cmd.Durability == fsapi.FileDurability
	case fsapi.Open:
		return cmd.Flags.Access != fsapi.ReadOnly
	}
	return false
}

func (s *Server) attr(ctx context.Context, cred fsapi.Cred, id fsapi.ObjectID) (*fsapi.Attr, error) {
	res, err := s.do(ctx, cred, fsapi.Command{Operation: fsapi.Getattr, Object: id})
	if err != nil {
		return nil, err
	}
	if res.Attr == nil {
		return nil, fsapi.IO
	}
	if err := liveAttr(res.Attr); err != nil {
		s.dropDeleted(ctx, id)
		return res.Attr, err
	}
	return res.Attr, nil
}

// fileHandle reads an nfs_fh3. ok is false for undecodable arguments; a
// well-formed but foreign or malformed handle reports bad.
func (s *Server) fileHandle(d *decoder) (id fsapi.ObjectID, bad bool) {
	fh := d.opaque(fhLimit)
	if d.err != nil {
		return id, false
	}
	id, valid := s.decodeHandle(fh)
	return id, !valid
}

func (s *Server) getattr(ctx context.Context, c *call, e *encoder) bool {
	id, bad := s.fileHandle(c.args)
	if c.args.err != nil {
		return false
	}
	if bad {
		fail(e, c.proc, nfs3ErrBadHandle)
		return true
	}
	a, err := s.attr(ctx, c.cred, id)
	if err != nil {
		fail(e, c.proc, objectStatus(err))
		return true
	}
	e.uint32(nfs3OK)
	s.fattr(e, a)
	return true
}

// lookupName looks name up in dir and takes the service's lookup reference.
// When the volume has no room for that reference's pin (task 2c5), the name
// is looked up without one and referenced is false: a client looks a name up
// before it removes it, so a full volume must still answer. The handle then
// behaves as one kept across a restart: it needs no reference, and answers
// STALE once the object has no name.
//
// NoSpace also comes from a full request queue, Limits.Lookups and
// Limits.Pins, so the second lookup also runs on volumes that are not full.
// That is harmless for the same reason: only the handle's life ends with the
// name instead of with the last use.
func (s *Server) lookupName(ctx context.Context, cred fsapi.Cred, dir fsapi.ObjectID, name string) (res fsapi.Result, referenced bool, err error) {
	cmd := fsapi.Command{Operation: fsapi.Lookup, Parent: dir, Name: name}
	res, err = s.do(ctx, cred, cmd)
	if !errors.Is(err, fsapi.NoSpace) {
		return res, err == nil, err
	}
	cmd.Unreferenced = true
	res, err = s.do(ctx, cred, cmd)
	return res, false, err
}

func (s *Server) lookup(ctx context.Context, c *call, e *encoder) bool {
	dir, bad := s.fileHandle(c.args)
	name := c.args.opaque(nameDecodeLimit)
	if c.args.err != nil {
		return false
	}
	if bad {
		fail(e, c.proc, nfs3ErrBadHandle)
		return true
	}
	if s.c.View.confined() && dir == s.c.View.Subtree && string(name) == ".." {
		name = []byte(".") // the view's root is its own parent
	}
	res, referenced, err := s.lookupName(ctx, c.cred, dir, string(name))
	if err == nil && res.Attr == nil {
		err = fsapi.IO
	}
	if err != nil {
		e.uint32(statusOf(err))
		s.postAttr(ctx, e, c.cred, dir)
		return true
	}
	// The lookup reference is kept by the drop rule (refs.go, task 265):
	// NFS clients hold no server state, so the front end ends it itself.
	child := res.Attr.Object
	if s.c.View.confined() && string(name) == ".." {
		if err := s.dotdot(ctx, dir, child); err != nil {
			if referenced {
				s.releaseAll(ctx, []release{{id: child, cred: c.cred}})
			}
			fail(e, c.proc, objectStatus(err))
			return true
		}
	}
	if !referenced {
		s.sawEntry(child, dir, string(name))
	} else if err := s.keepRef(ctx, c.cred, child, dir, string(name)); err != nil {
		e.uint32(statusOf(err))
		s.postAttr(ctx, e, c.cred, dir)
		return true
	}
	e.uint32(nfs3OK)
	e.opaque(encodeHandle(child))
	e.bool(true)
	s.fattr(e, res.Attr)
	s.postAttr(ctx, e, c.cred, dir)
	return true
}

func (s *Server) access(ctx context.Context, c *call, e *encoder) bool {
	id, bad := s.fileHandle(c.args)
	want := c.args.uint32()
	if c.args.err != nil {
		return false
	}
	if bad {
		fail(e, c.proc, nfs3ErrBadHandle)
		return true
	}
	a, err := s.attr(ctx, c.cred, id)
	if err != nil {
		fail(e, c.proc, objectStatus(err))
		return true
	}
	e.uint32(nfs3OK)
	e.bool(true)
	s.fattr(e, a)
	bits := accessBits(c.cred, a)
	if s.c.View.ReadOnly {
		bits &^= access3Modify | access3Extend | access3Delete
	}
	e.uint32(want & bits)
	return true
}

// accessBits is advisory (RFC 1813 ACCESS); every later operation is still
// checked by the service's own permission policy.
func accessBits(cred fsapi.Cred, a *fsapi.Attr) uint32 {
	var rwx uint16
	switch {
	case cred.UID == 0:
		rwx = 6
		if a.Kind == fsapi.Directory || a.Mode&0o111 != 0 {
			rwx |= 1
		}
	case cred.UID == a.UID:
		rwx = a.Mode >> 6 & 7
	case cred.GID == a.GID || inGroups(cred.Groups, a.GID):
		rwx = a.Mode >> 3 & 7
	default:
		rwx = a.Mode & 7
	}
	var out uint32
	if rwx&4 != 0 {
		out |= access3Read
	}
	if rwx&2 != 0 {
		out |= access3Modify | access3Extend
		if a.Kind == fsapi.Directory {
			out |= access3Delete
		}
	}
	if rwx&1 != 0 {
		if a.Kind == fsapi.Directory {
			out |= access3Lookup
		} else {
			out |= access3Execute
		}
	}
	return out
}

func inGroups(groups []uint32, gid uint32) bool {
	for _, g := range groups {
		if g == gid {
			return true
		}
	}
	return false
}

func (s *Server) read(ctx context.Context, c *call, e *encoder) bool {
	id, bad := s.fileHandle(c.args)
	offset := c.args.uint64()
	count := c.args.uint32()
	if c.args.err != nil {
		return false
	}
	if bad {
		fail(e, c.proc, nfs3ErrBadHandle)
		return true
	}
	if offset > math.MaxInt64 {
		e.uint32(nfs3ErrInval)
		s.postAttr(ctx, e, c.cred, id)
		return true
	}
	count = min(count, uint32(s.c.IOBytes))
	var before *fsapi.Attr
	if s.c.Shared {
		var err error
		if before, err = s.attr(ctx, c.cred, id); err != nil {
			fail(e, c.proc, objectStatus(err))
			return true
		}
	}
	var data []byte
	err := s.withOpen(ctx, c.cred, c.epoch, id, fsapi.ReadOnly, func(h fsapi.OpenHandle, g fsapi.UUID) error {
		res, err := s.do(ctx, c.cred, fsapi.Command{Operation: fsapi.Read, Handle: h, Generation: g, Offset: int64(offset), Size: int64(count)})
		data = res.Data
		return err
	})
	if err != nil {
		e.uint32(objectStatus(err))
		s.postAttr(ctx, e, c.cred, id)
		return true
	}
	a := before
	if a == nil {
		if a, err = s.attr(ctx, c.cred, id); err != nil {
			e.uint32(objectStatus(err))
			e.bool(false)
			return true
		}
	}
	e.uint32(nfs3OK)
	e.bool(true)
	s.fattr(e, a)
	e.uint32(uint32(len(data)))
	// The file can have become shorter since before: no bytes are its end too.
	e.bool(int64(offset)+int64(len(data)) >= a.Size || before != nil && len(data) == 0 && count > 0)
	e.opaque(data)
	return true
}

// write answers FILE_SYNC only after the service has completed both the
// write and a file-durability sync of it. No acknowledged byte exists only
// in this layer: an error after admission is reported, never hidden.
func (s *Server) write(ctx context.Context, c *call, e *encoder) bool {
	id, bad := s.fileHandle(c.args)
	offset := c.args.uint64()
	count := c.args.uint32()
	c.args.uint32() // stable_how: every write is answered FILE_SYNC
	data := c.args.opaque(s.c.IOBytes)
	if c.args.err != nil {
		return false
	}
	if bad {
		fail(e, c.proc, nfs3ErrBadHandle)
		return true
	}
	if int(count) < len(data) {
		data = data[:count]
	}
	if offset > math.MaxInt64 || fsapi.ValidateRange(int64(offset), int64(len(data))) != nil {
		e.uint32(nfs3ErrInval)
		s.wcc(ctx, e, c.cred, id)
		return true
	}
	var written int64
	err := s.withOpen(ctx, c.cred, c.epoch, id, fsapi.WriteOnly, func(h fsapi.OpenHandle, g fsapi.UUID) error {
		res, err := s.do(ctx, c.cred, fsapi.Command{Operation: fsapi.Write, Handle: h, Generation: g, Offset: int64(offset), Data: data})
		if err != nil {
			return err
		}
		written = res.Count
		_, err = s.do(ctx, c.cred, fsapi.Command{Operation: fsapi.Sync, Handle: h, Generation: g, Durability: fsapi.FileDurability})
		return err
	})
	if err != nil {
		e.uint32(objectStatus(err))
		s.wcc(ctx, e, c.cred, id)
		return true
	}
	e.uint32(nfs3OK)
	s.wcc(ctx, e, c.cred, id)
	e.uint32(uint32(written))
	e.uint32(stableFileSync)
	e.fixed(s.verifier[:])
	return true
}

// sattr3 is a decoded NFSv3 sattr3. CREATE, MKDIR and SYMLINK honour only
// mode (the owner comes from the caller's credentials, the group from the
// service's creation rules); SETATTR maps every field.
type sattr3 struct {
	mode, uid, gid *uint32
	size           *uint64
	atime, mtime   timeSet
	invalid        bool
}

// timeSet is a set_atime or set_mtime: how is DONT_CHANGE (0),
// SET_TO_SERVER_TIME (1) or SET_TO_CLIENT_TIME (2) with t.
type timeSet struct {
	how uint32
	t   fsapi.Timestamp
}

func readSattr(d *decoder) sattr3 {
	var a sattr3
	for _, p := range []**uint32{&a.mode, &a.uid, &a.gid} {
		if d.bool() {
			v := d.uint32()
			*p = &v
		}
	}
	if d.bool() {
		v := d.uint64()
		a.size = &v
	}
	for _, ts := range []*timeSet{&a.atime, &a.mtime} {
		ts.how = d.uint32()
		switch ts.how {
		case 0, 1:
		case 2:
			ts.t = fsapi.Timestamp{Seconds: int64(d.uint32()), Nanoseconds: d.uint32()}
			if !ts.t.Valid() {
				a.invalid = true
			}
		default:
			a.invalid = true
		}
	}
	return a
}

func (s *Server) create(ctx context.Context, c *call, e *encoder) bool {
	dir, bad := s.fileHandle(c.args)
	name := c.args.opaque(nameDecodeLimit)
	how := c.args.uint32()
	var attrs sattr3
	var verf [8]byte
	switch how {
	case createUnchecked, createGuarded:
		attrs = readSattr(c.args)
	case createExclusive:
		copy(verf[:], c.args.fixed(8))
	default:
		return false
	}
	if c.args.err != nil {
		return false
	}
	if bad {
		fail(e, c.proc, nfs3ErrBadHandle)
		return true
	}
	var attr *fsapi.Attr
	var status uint32
	if how == createExclusive {
		attr, status = s.createExclusive(ctx, c.cred, dir, string(name), verf)
	} else {
		attr, status = s.createFile(ctx, c.cred, dir, string(name), how, attrs)
	}
	e.uint32(status)
	if status == nfs3OK {
		e.bool(true)
		e.opaque(encodeHandle(attr.Object))
		e.bool(true)
		s.fattr(e, attr)
	}
	s.wcc(ctx, e, c.cred, dir)
	return true
}

// createFile runs one UNCHECKED or GUARDED CREATE, commits the parent
// directory (durability.go) and drops the open and lookup references it
// acquired. A failed drop does not turn the reply into an error, because
// the file exists (see settle); a failed commit does. EXCLUSIVE is
// createExclusive.
func (s *Server) createFile(ctx context.Context, cred fsapi.Cred, dir fsapi.ObjectID, name string, how uint32, attrs sattr3) (*fsapi.Attr, uint32) {
	if how != createUnchecked && how != createGuarded {
		return nil, nfs3ErrNotSupp
	}
	if attrs.invalid || attrs.size != nil && *attrs.size != 0 {
		return nil, nfs3ErrInval
	}
	mode := uint16(0o600)
	if attrs.mode != nil {
		mode = uint16(*attrs.mode & 0o7777)
	}
	flags := fsapi.OpenFlags{Access: fsapi.ReadOnly, Create: true, Exclusive: how == createGuarded}
	if attrs.size != nil {
		flags.Access, flags.Truncate = fsapi.WriteOnly, true
	}
	res, err := s.do(ctx, cred, fsapi.Command{Operation: fsapi.Create, Parent: dir, Name: name, Mode: mode, Flags: flags})
	if err == nil && res.Attr == nil {
		err = fsapi.IO
	}
	if err != nil {
		return nil, statusOf(err)
	}
	cerr := s.commitDir(ctx, cred, dir)
	if st := s.settle(ctx, cred, res.Handle, res.Generation, res.Attr.Object, dir, name); st != nfs3OK {
		return nil, st
	}
	if cerr != nil {
		return nil, statusOf(cerr)
	}
	return res.Attr, nfs3OK
}

func (s *Server) commit(ctx context.Context, c *call, e *encoder) bool {
	id, bad := s.fileHandle(c.args)
	c.args.uint64()
	c.args.uint32()
	if c.args.err != nil {
		return false
	}
	if bad {
		fail(e, c.proc, nfs3ErrBadHandle)
		return true
	}
	a, err := s.attr(ctx, c.cred, id)
	if err == nil {
		durability := fsapi.FileDurability
		if a.Kind == fsapi.Directory {
			durability = fsapi.DirectoryDurability
		}
		_, err = s.do(ctx, c.cred, fsapi.Command{Operation: fsapi.Sync, Object: id, Durability: durability})
	}
	if err != nil {
		e.uint32(objectStatus(err))
		s.wcc(ctx, e, c.cred, id)
		return true
	}
	e.uint32(nfs3OK)
	s.wcc(ctx, e, c.cred, id)
	e.fixed(s.verifier[:])
	return true
}

func (s *Server) fsstat(ctx context.Context, c *call, e *encoder) bool {
	id, bad := s.fileHandle(c.args)
	if c.args.err != nil {
		return false
	}
	if bad {
		fail(e, c.proc, nfs3ErrBadHandle)
		return true
	}
	res, err := s.do(ctx, c.cred, fsapi.Command{Operation: fsapi.Statfs, Object: id})
	if err == nil && res.Capacity == nil {
		err = fsapi.IO
	}
	if err != nil {
		e.uint32(objectStatus(err))
		s.postAttr(ctx, e, c.cred, id)
		return true
	}
	e.uint32(nfs3OK)
	s.postAttr(ctx, e, c.cred, id)
	cp := res.Capacity
	e.uint64(cp.Bytes)
	e.uint64(cp.BytesFree)
	e.uint64(cp.BytesFree)
	e.uint64(cp.Objects)
	e.uint64(cp.ObjectsFree)
	e.uint64(cp.ObjectsFree)
	e.uint32(0) // invarsec: counters may change at any time
	return true
}

func (s *Server) fsinfo(ctx context.Context, c *call, e *encoder) bool {
	id, bad := s.fileHandle(c.args)
	if c.args.err != nil {
		return false
	}
	if bad {
		fail(e, c.proc, nfs3ErrBadHandle)
		return true
	}
	a, err := s.attr(ctx, c.cred, id)
	if err != nil {
		fail(e, c.proc, objectStatus(err))
		return true
	}
	io := uint32(s.c.IOBytes)
	e.uint32(nfs3OK)
	e.bool(true)
	s.fattr(e, a)
	e.uint32(io)   // rtmax
	e.uint32(io)   // rtpref
	e.uint32(4096) // rtmult
	e.uint32(io)   // wtmax
	e.uint32(io)   // wtpref
	e.uint32(4096) // wtmult
	e.uint32(io)   // dtpref
	e.uint64(math.MaxInt64)
	e.uint32(0) // time_delta: nanosecond timestamps
	e.uint32(1)
	e.uint32(0x0008 | 0x0010) // FSF3_HOMOGENEOUS | FSF3_CANSETTIME
	return true
}

func (s *Server) pathconf(ctx context.Context, c *call, e *encoder) bool {
	id, bad := s.fileHandle(c.args)
	if c.args.err != nil {
		return false
	}
	if bad {
		fail(e, c.proc, nfs3ErrBadHandle)
		return true
	}
	a, err := s.attr(ctx, c.cred, id)
	if err != nil {
		fail(e, c.proc, objectStatus(err))
		return true
	}
	e.uint32(nfs3OK)
	e.bool(true)
	s.fattr(e, a)
	e.uint32(math.MaxUint32) // linkmax: the service reports TooManyLinks itself
	e.uint32(nameLimit)
	e.bool(true)  // no_trunc
	e.bool(true)  // chown_restricted
	e.bool(false) // case_insensitive
	e.bool(true)  // case_preserving
	return true
}

// postAttr writes post_op_attr; a failed read is reported as absent.
func (s *Server) postAttr(ctx context.Context, e *encoder, cred fsapi.Cred, id fsapi.ObjectID) {
	a, err := s.attr(ctx, cred, id)
	if err != nil {
		e.bool(false)
		return
	}
	e.bool(true)
	s.fattr(e, a)
}

// wcc writes wcc_data without pre-operation attributes, so clients
// revalidate their caches instead of trusting a guessed before-image.
//
// With Config.Shared there are no attributes at all. Linux takes those of a WRITE
// or a REMOVE for what its own call made, and keeps its other pages and names.
// Another node's change just before the reply would stay hidden behind them.
func (s *Server) wcc(ctx context.Context, e *encoder, cred fsapi.Cred, id fsapi.ObjectID) {
	e.bool(false)
	if s.c.Shared {
		e.bool(false)
		return
	}
	s.postAttr(ctx, e, cred, id)
}

const (
	nf3Reg = 1
	nf3Dir = 2
	nf3Lnk = 5
)

func (s *Server) fattr(e *encoder, a *fsapi.Attr) {
	switch a.Kind {
	case fsapi.Directory:
		e.uint32(nf3Dir)
	case fsapi.Symlink:
		e.uint32(nf3Lnk)
	default:
		e.uint32(nf3Reg)
	}
	e.uint32(uint32(a.Mode))
	e.uint32(uint32(min(a.Nlink, math.MaxUint32)))
	e.uint32(a.UID)
	e.uint32(a.GID)
	size := uint64(max(a.Size, 0))
	e.uint64(size)
	e.uint64(size) // used: logical bytes; physical usage is not exposed
	e.uint32(0)    // rdev
	e.uint32(0)
	e.uint64(binary.BigEndian.Uint64(s.c.Volume[:8]))
	e.uint64(fileID(a.Object))
	for _, t := range []fsapi.Timestamp{a.Atime, a.Mtime, a.Ctime} {
		e.uint32(uint32(min(max(t.Seconds, 0), math.MaxUint32)))
		e.uint32(t.Nanoseconds)
	}
}

// fileID folds the never-reused allocation into the 64-bit NFS fileid.
func fileID(id fsapi.ObjectID) uint64 {
	v := binary.BigEndian.Uint64(id.Allocation[:8]) ^ binary.BigEndian.Uint64(id.Allocation[8:])
	if v == 0 {
		return 1
	}
	return v
}

// finalRefusalOptional reports whether New may run without
// Config.FinalRefusal: only in a test binary, for stub services.
var finalRefusalOptional = testing.Testing
