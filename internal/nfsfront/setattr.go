package nfsfront

import (
	"context"
	"math"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// setattr answers SETATTR (RFC 1813 section 3.3.2). The service checks who
// may change what (owner, chown and chgrp rules, write access for size).
func (s *Server) setattr(ctx context.Context, c *call, e *encoder) bool {
	id, bad := s.fileHandle(c.args)
	attrs := readSattr(c.args)
	var guard *fsapi.Timestamp
	if c.args.bool() {
		guard = &fsapi.Timestamp{Seconds: int64(c.args.uint32()), Nanoseconds: c.args.uint32()}
	}
	if c.args.err != nil {
		return false
	}
	if bad {
		fail(e, c.proc, nfs3ErrBadHandle)
		return true
	}
	a, status := s.applySetattr(ctx, c.cred, id, attrs, guard)
	e.uint32(status)
	e.bool(false) // no pre-operation attributes: clients revalidate
	if a != nil {
		e.bool(true)
		s.fattr(e, a)
	} else {
		s.postAttr(ctx, e, c.cred, id)
	}
	return true
}

// setattrCommand maps sattr3 to one service command: Setattr for mode,
// owner and times, or Truncate for a size with optional times. A size
// together with mode or owner would be two mutations, so it is refused
// (NOTSUPP) before any effect, as the FUSE adapter does. A status other
// than OK is the answer; a command with Operation 0 changes nothing.
func setattrCommand(id fsapi.ObjectID, a sattr3) (fsapi.Command, uint32) {
	if a.invalid {
		return fsapi.Command{}, nfs3ErrInval
	}
	c := fsapi.Command{Object: id}
	if a.mode != nil {
		v := uint16(*a.mode & 0o7777)
		c.Attributes.Mode = &v
	}
	c.Attributes.UID, c.Attributes.GID = a.uid, a.gid
	setTime(a.atime, &c.Attributes.Atime, &c.Attributes.AtimeNow)
	setTime(a.mtime, &c.Attributes.Mtime, &c.Attributes.MtimeNow)
	if a.size != nil {
		if a.mode != nil || a.uid != nil || a.gid != nil {
			return fsapi.Command{}, nfs3ErrNotSupp
		}
		if *a.size > math.MaxInt64 {
			return fsapi.Command{}, nfs3ErrFBig
		}
		at := c.Attributes
		c.Operation, c.Size, c.Attributes = fsapi.Truncate, int64(*a.size), fsapi.Attributes{}
		c.TruncateTimes = fsapi.TruncateTimes{Atime: at.Atime, Mtime: at.Mtime, AtimeNow: at.AtimeNow, MtimeNow: at.MtimeNow}
		return c, nfs3OK
	}
	at := c.Attributes
	if at.Mode != nil || at.UID != nil || at.GID != nil || at.Atime != nil || at.Mtime != nil || at.AtimeNow || at.MtimeNow {
		c.Operation = fsapi.Setattr
	}
	return c, nfs3OK
}

func setTime(t timeSet, value **fsapi.Timestamp, now *bool) {
	switch t.how {
	case 1:
		*now = true
	case 2:
		v := t.t
		*value = &v
	}
}

// applySetattr checks the ctime guard, then runs the command. The guard is
// checked by a separate GETATTR, so a change between the check and the
// command is not detected; RFC 1813 allows that for a non-atomic server.
func (s *Server) applySetattr(ctx context.Context, cred fsapi.Cred, id fsapi.ObjectID, a sattr3, guard *fsapi.Timestamp) (*fsapi.Attr, uint32) {
	cmd, status := setattrCommand(id, a)
	if status != nfs3OK {
		return nil, status
	}
	if guard != nil || cmd.Operation == 0 {
		cur, err := s.attr(ctx, cred, id)
		if err != nil {
			return nil, objectStatus(err)
		}
		if guard != nil && cur.Ctime != *guard {
			return cur, nfs3ErrNotSync
		}
		if cmd.Operation == 0 {
			return cur, nfs3OK
		}
	}
	res, err := s.do(ctx, cred, cmd)
	if res.NotOwner {
		return nil, nfs3ErrPerm // EPERM as on a local filesystem (task 1c5)
	}
	if err == nil {
		err = s.commitObject(ctx, cred, id, res.Attr)
	}
	if err != nil {
		return nil, objectStatus(err)
	}
	return res.Attr, nfs3OK
}
