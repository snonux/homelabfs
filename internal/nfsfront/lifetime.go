package nfsfront

import (
	"context"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Object lifetimes without NFS opens (task 755, NFS4).
//
// NFSv3 has no open or close. The front end keeps service lookup
// references only by its own drop rule (refs.go, task 265), and open
// handles for one call. An object without names (link count 0) is therefore
// deleted for every NFS client, even while the service still keeps it as an
// orphan for other users or until a reap: its handle answers STALE, and no
// data or attributes of it leave. A Linux client keeps a file it has open
// across an unlink by renaming it (silly rename), which needs no server
// state. A new object under an old name has a new allocation and therefore
// a new handle.

// liveAttr refuses an object that has no names left.
func liveAttr(a *fsapi.Attr) error {
	if a.Nlink == 0 {
		return fsapi.Stale
	}
	return nil
}

// local refuses a command addressing an object of another volume. Such a
// handle is well formed but not ours, so it is stale here (RFC 1813), and
// the command never reaches the service.
func (s *Server) local(cmd fsapi.Command) error {
	for _, id := range []fsapi.ObjectID{cmd.Object, cmd.Parent, cmd.Destination} {
		if id.Valid() && id.Home != s.c.Volume {
			return fsapi.Stale
		}
	}
	return nil
}

// checksOwnHandle lists procedures whose own first service call already
// refuses a deleted or foreign object (through attr or withOpen). Every
// other gated procedure gets the check in staleHandles before it runs.
func checksOwnHandle(proc uint32) bool {
	return proc == procGetattr || proc == procRead || proc == procWrite
}

// staleHandles checks the handles of a call's arguments: the one every
// NFSv3 argument list starts with, and the second directory of RENAME and
// LINK. It reports true when one is a well-formed handle of a deleted or
// foreign object. Other outcomes are left to the procedure.
func (s *Server) staleHandles(ctx context.Context, c *call) bool {
	if checksOwnHandle(c.proc) {
		return false
	}
	d := *c.args
	for _, id := range s.argHandles(&d, c.proc) {
		if _, err := s.attr(ctx, c.cred, id); err != nil && objectStatus(err) == nfs3ErrStale {
			return true
		}
	}
	return false
}

// argHandles decodes the well-formed handles of an argument list.
func (s *Server) argHandles(d *decoder, proc uint32) []fsapi.ObjectID {
	var ids []fsapi.ObjectID
	add := func() {
		if id, bad := s.fileHandle(d); d.err == nil && !bad {
			ids = append(ids, id)
		}
	}
	add()
	switch proc {
	case procRename: // from: dir, name; to: dir, name
		d.opaque(nameDecodeLimit)
		add()
	case procLink: // file; link: dir, name
		add()
	}
	return ids
}
