package nfsfront

import (
	"context"
	"encoding/binary"
	"errors"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Durability rule of the NFS front end (task 655, NFS3): no reply reports a
// change before the service has committed it.
//
//   - WRITE: the file's data and metadata, by a FileDurability Sync of the
//     written handle, then FILE_SYNC (write in nfs3.go).
//   - COMMIT: a FileDurability or DirectoryDurability Sync of the object.
//   - Every namespace change (CREATE, MKDIR, SYMLINK, REMOVE, RMDIR, RENAME
//     on both directories, LINK): commitDir on the changed directory before
//     NFS3_OK. SETATTR: commitObject on the changed object. EXCLUSIVE
//     CREATE: commitExclusive (the file's verifier, then the directory).
//     MKNOD is not implemented (NOTSUPP).
//
// fsapi makes directory durability explicit, so a completed Create alone is
// not enough. A failed commit is answered with an error, never NFS3_OK; the
// change may still exist (fsapi does not roll back), and a retry finds it.

// commitDir covers the namespace changes in dir and everything before them.
func (s *Server) commitDir(ctx context.Context, cred fsapi.Cred, dir fsapi.ObjectID) error {
	_, err := s.do(ctx, cred, fsapi.Command{Operation: fsapi.Sync, Object: dir, Durability: fsapi.DirectoryDurability})
	return err
}

// commitObject covers a changed object's metadata (SETATTR): a
// DirectoryDurability Sync for a directory, a FileDurability Sync otherwise.
// a is the object's attributes after the change, or nil.
func (s *Server) commitObject(ctx context.Context, cred fsapi.Cred, id fsapi.ObjectID, a *fsapi.Attr) error {
	if a == nil {
		var err error
		if a, err = s.attr(ctx, cred, id); err != nil {
			return err
		}
	}
	durability := fsapi.FileDurability
	if a.Kind == fsapi.Directory {
		durability = fsapi.DirectoryDurability
	}
	_, err := s.do(ctx, cred, fsapi.Command{Operation: fsapi.Sync, Object: id, Durability: durability})
	return err
}

// EXCLUSIVE CREATE (RFC 1813 section 3.3.8) keeps the client's 8-byte
// verifier in the new file's atime and mtime seconds, as knfsd does. The
// times are file metadata, so a FileDurability Sync of the new file commits
// them (fsapi contract: DirectoryDurability covers only namespace changes),
// then a DirectoryDurability Sync of the parent commits the name. So the
// verifier survives a restart or a crash, and a retransmission finds the
// file it created. The client's following SETATTR replaces both times.
func exclusiveTimes(v [8]byte) (atime, mtime fsapi.Timestamp) {
	return fsapi.Timestamp{Seconds: int64(binary.BigEndian.Uint32(v[:4]))}, fsapi.Timestamp{Seconds: int64(binary.BigEndian.Uint32(v[4:]))}
}

func holdsVerifier(a *fsapi.Attr, v [8]byte) bool {
	at, mt := exclusiveTimes(v)
	return a.Kind == fsapi.Regular && a.Atime == at && a.Mtime == mt
}

// createExclusive runs one EXCLUSIVE CREATE. A file of that name that holds
// the same verifier is the result of an earlier execution of this call: it
// is answered again, after a commit, instead of EXIST.
//
// Known gap: if the server crashes between the Create and the Setattr that
// stores the verifier, the retransmission finds a file without it and gets
// EXIST (fail closed; the client reports EEXIST for a file it created).
func (s *Server) createExclusive(ctx context.Context, cred fsapi.Cred, dir fsapi.ObjectID, name string, v [8]byte) (*fsapi.Attr, uint32) {
	flags := fsapi.OpenFlags{Access: fsapi.ReadOnly, Create: true, Exclusive: true}
	res, err := s.do(ctx, cred, fsapi.Command{Operation: fsapi.Create, Parent: dir, Name: name, Mode: 0o600, Flags: flags})
	if err == nil && res.Attr == nil {
		err = fsapi.IO
	}
	if errors.Is(err, fsapi.Exists) {
		return s.exclusiveRetry(ctx, cred, dir, name, v)
	}
	if err != nil {
		return nil, statusOf(err)
	}
	attr := res.Attr
	at, mt := exclusiveTimes(v)
	set, err := s.do(ctx, cred, fsapi.Command{Operation: fsapi.Setattr, Object: attr.Object, Attributes: fsapi.Attributes{Atime: &at, Mtime: &mt}})
	switch {
	case err != nil:
	case set.Attr == nil:
		// Never answer the pre-Setattr attributes as the result.
		err = fsapi.IO
	default:
		attr = set.Attr
		err = s.commitExclusive(ctx, cred, dir, attr.Object)
	}
	// A failed drop does not fail the reply (settle); a failed Setattr or
	// commit does.
	if st := s.settle(ctx, cred, res.Handle, res.Generation, attr.Object, dir, name); st != nfs3OK {
		return nil, st
	}
	if err != nil {
		return nil, statusOf(err)
	}
	return attr, nfs3OK
}

func (s *Server) exclusiveRetry(ctx context.Context, cred fsapi.Cred, dir fsapi.ObjectID, name string, v [8]byte) (*fsapi.Attr, uint32) {
	res, err := s.do(ctx, cred, fsapi.Command{Operation: fsapi.Lookup, Parent: dir, Name: name})
	if err != nil {
		return nil, statusOf(err)
	}
	if res.Attr == nil {
		return nil, nfs3ErrIO
	}
	if st := s.settle(ctx, cred, 0, fsapi.UUID{}, res.Attr.Object, dir, name); st != nfs3OK {
		return nil, st
	}
	if !holdsVerifier(res.Attr, v) {
		return nil, nfs3ErrExist
	}
	// The first execution may have answered IO after a failed commit: commit
	// again before NFS3_OK.
	if err := s.commitExclusive(ctx, cred, dir, res.Attr.Object); err != nil {
		return nil, statusOf(err)
	}
	return res.Attr, nfs3OK
}

// commitExclusive commits an exclusive file's verifier (FileDurability of the
// file), then its name (DirectoryDurability of the parent).
func (s *Server) commitExclusive(ctx context.Context, cred fsapi.Cred, dir, file fsapi.ObjectID) error {
	if _, err := s.do(ctx, cred, fsapi.Command{Operation: fsapi.Sync, Object: file, Durability: fsapi.FileDurability}); err != nil {
		return err
	}
	return s.commitDir(ctx, cred, dir)
}
