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
//   - Every namespace or metadata change (CREATE now; MKDIR, REMOVE, RENAME,
//     LINK, SYMLINK and SETATTR when they arrive): commitDir on the changed
//     directory, or commitFile on the changed object, before NFS3_OK.
//
// fsapi makes directory durability explicit, so a completed Create alone is
// not enough. A failed commit is answered with an error, never NFS3_OK; the
// change may still exist (fsapi does not roll back), and a retry finds it.

// commitDir covers the namespace changes in dir and everything before them.
func (s *Server) commitDir(ctx context.Context, cred fsapi.Cred, dir fsapi.ObjectID) error {
	_, err := s.do(ctx, cred, fsapi.Command{Operation: fsapi.Sync, Object: dir, Durability: fsapi.DirectoryDurability})
	return err
}

// commitFile covers the data and metadata of a regular file.
func (s *Server) commitFile(ctx context.Context, cred fsapi.Cred, id fsapi.ObjectID) error {
	_, err := s.do(ctx, cred, fsapi.Command{Operation: fsapi.Sync, Object: id, Durability: fsapi.FileDurability})
	return err
}

// EXCLUSIVE CREATE (RFC 1813 section 3.3.8) keeps the client's 8-byte
// verifier in the new file's atime and mtime seconds, as knfsd does. The
// service journals it with the file, so it survives a restart or a crash,
// and a retransmission finds the file it created. The client's following
// SETATTR replaces both times.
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
	if err == nil && set.Attr != nil {
		attr = set.Attr
	}
	if err == nil {
		err = s.commitDir(ctx, cred, dir)
	}
	if rerr := s.drop(ctx, cred, res.Handle, res.Generation, attr.Object); err == nil {
		err = rerr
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
	_, err = s.do(ctx, cred, fsapi.Command{Operation: fsapi.Forget, Object: res.Attr.Object, Count: 1})
	if err != nil {
		return nil, statusOf(err)
	}
	if !holdsVerifier(res.Attr, v) {
		return nil, nfs3ErrExist
	}
	if err := s.commitDir(ctx, cred, dir); err != nil {
		return nil, statusOf(err)
	}
	return res.Attr, nfs3OK
}

// drop releases the open handle and the lookup reference a Create acquired.
func (s *Server) drop(ctx context.Context, cred fsapi.Cred, h fsapi.OpenHandle, g fsapi.UUID, id fsapi.ObjectID) error {
	_, err := s.do(ctx, cred, fsapi.Command{Operation: fsapi.Release, Handle: h, Generation: g})
	if _, ferr := s.do(ctx, cred, fsapi.Command{Operation: fsapi.Forget, Object: id, Count: 1}); err == nil {
		err = ferr
	}
	return err
}
