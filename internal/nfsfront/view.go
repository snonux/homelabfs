package nfsfront

import (
	"fmt"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Views (task oa5, docs/spec/CSI.md "One export per view", decision D8).
//
// An NFS call names no view, so each view is one Server with its own
// listener and its own Authority (ViewSet, viewset.go), and the listener a
// call arrives on decides what it may do. The front end enforces the view;
// the client's "ro" mount flag and its choice of handles are not trusted:
//
//   - Read-only: every procedure that changes the volume answers
//     NFS3ERR_ROFS before its arguments are decoded and before anything
//     reaches the service (checked in authority.go). COMMIT is refused too:
//     nothing written through this view can need it, and it makes the
//     service write. A second guard in Server.do refuses every command not
//     known to only observe. ACCESS offers no write.
//   - Subtree: the export's root is the subtree's directory, ".." there is
//     the directory itself, and every handle in a call's arguments must name
//     an object below it now (confine.go); otherwise the call answers
//     NFS3ERR_STALE and does nothing. FSSTAT still reports the whole volume.
//
// Admission comes first: a view that is not serving answers JUKEBOX or IO
// to mutations as well.

// View limits what one Server exports. The zero value is the whole volume,
// read-write, and adds no check.
type View struct {
	// ReadOnly refuses every mutation with NFS3ERR_ROFS.
	ReadOnly bool
	// Subtree, if set, is the directory exported as "/". It is an object, not
	// a path: the view follows the directory if it is renamed.
	Subtree fsapi.ObjectID
}

// normalize checks the view and turns the volume's root as a subtree into
// the whole volume.
func (v *View) normalize(volume fsapi.UUID, root fsapi.ObjectID) error {
	switch {
	case v.Subtree == fsapi.ObjectID{}:
	case !v.Subtree.Valid() || v.Subtree.Home != volume:
		return fmt.Errorf("nfsfront: %w: subtree of the view", fsapi.Invalid)
	case v.Subtree == root:
		v.Subtree = fsapi.ObjectID{}
	}
	return nil
}

func (v View) confined() bool { return v.Subtree != fsapi.ObjectID{} }

// exportRoot is the directory the view exports as "/".
func (s *Server) exportRoot() fsapi.ObjectID {
	if s.c.View.confined() {
		return s.c.View.Subtree
	}
	return s.c.Root
}

// mutates lists the procedures a read-only view refuses.
func mutates(proc uint32) bool { return nonIdempotent[proc] || proc == procCommit }

// observes reports a command that changes no file, directory or attribute.
// Release, Forget and Reap only end references the front end itself held.
func observes(c fsapi.Command) bool {
	switch c.Operation {
	case fsapi.Lookup, fsapi.Getattr, fsapi.Read, fsapi.Readdir, fsapi.Readlink, fsapi.Statfs, fsapi.Release, fsapi.Forget, fsapi.Reap:
		return true
	case fsapi.Open:
		return c.Flags.Access == fsapi.ReadOnly && !c.Flags.Create && !c.Flags.Truncate
	}
	return false
}
