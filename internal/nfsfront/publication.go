package nfsfront

import "context"

// What a host needs to publish a view (task sa5, docs/spec/CSI.md).

// RootFileID is the fileid of the export's root: the inode number a client sees
// on its mount point, by which it verifies the mount.
func (s *Server) RootFileID() uint64 { return fileID(s.exportRoot()) }

// ReadOnly reports whether this server refuses every mutation, for a caller that must say
// what the export enforces and not what it was asked to.
func (s *Server) ReadOnly() bool { return s.c.View.ReadOnly }

// DropReferences gives up every service reference and cached handle that a
// revoked view still keeps, so that an ended stage holds no unlinked file's
// space. It is for the end of a stage only: the caller has revoked the
// authority, grants it no more while this runs, and still owns the service. It
// changes no name and no file content. Unless the domain is closed it returns
// ErrNotClosed and does nothing. A reference the service refuses to take back
// is counted in LeakedReferences.
func (s *Server) DropReferences(ctx context.Context) error {
	if !s.auth.Quiesced() {
		return ErrNotClosed
	}
	s.releaseAll(ctx, s.refs.drain())
	return nil
}
