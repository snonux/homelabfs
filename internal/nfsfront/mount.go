package nfsfront

import "git.buetow.org/homelabfs/internal/fsapi"

// File handles carry the object identity only, so they stay valid across a
// daemon restart and across renames. Layout: "HFS" 0x01, Home, Allocation.
// Home is the object's volume. The allocation is a random 122-bit UUID that
// the service checks only against live allocations, so it is not reused in
// practice (a collision is probabilistic, not excluded): it also names the
// object incarnation, and a deleted object's handle stays stale. No node,
// server instance, session or credential is in a handle.
const handleSize = 4 + 16 + 16

var handleMagic = [4]byte{'H', 'F', 'S', 1}

func encodeHandle(id fsapi.ObjectID) []byte {
	b := make([]byte, 0, handleSize)
	b = append(b, handleMagic[:]...)
	b = append(b, id.Home[:]...)
	return append(b, id.Allocation[:]...)
}

// decodeHandle accepts well-formed handles. A handle of another volume is
// well formed but stale here; Server.local refuses it before dispatch.
func (s *Server) decodeHandle(fh []byte) (fsapi.ObjectID, bool) {
	var id fsapi.ObjectID
	if len(fh) != handleSize || [4]byte(fh[:4]) != handleMagic {
		return id, false
	}
	copy(id.Home[:], fh[4:20])
	copy(id.Allocation[:], fh[20:])
	return id, id.Valid()
}

// MOUNT v3 procedures (RFC 1813 appendix I).
const (
	mountNull    = 0
	mountMnt     = 1
	mountDump    = 2
	mountUmnt    = 3
	mountUmntAll = 4
	mountExport  = 5

	mnt3OK    = 0
	mnt3NoEnt = 2
)

// exportPath is the single export of one server: the root of its view.
const exportPath = "/"

func (s *Server) mount(c *call) []byte {
	switch c.proc {
	case mountNull:
		return accepted(c.xid, acceptSuccess).b
	case mountMnt:
		if c.flavor != authSys {
			return tooWeak(c.xid)
		}
		path := c.args.opaque(1024)
		if c.args.err != nil {
			return accepted(c.xid, acceptGarbageArgs).b
		}
		e := accepted(c.xid, acceptSuccess)
		if string(path) != exportPath {
			e.uint32(mnt3NoEnt)
			return e.b
		}
		e.uint32(mnt3OK)
		e.opaque(encodeHandle(s.exportRoot()))
		e.uint32(1)
		e.uint32(authSys)
		return e.b
	case mountDump:
		e := accepted(c.xid, acceptSuccess)
		e.bool(false)
		return e.b
	case mountUmnt, mountUmntAll:
		// Mount state is not tracked: unmount is a successful no-op.
		return accepted(c.xid, acceptSuccess).b
	case mountExport:
		e := accepted(c.xid, acceptSuccess)
		e.bool(true)
		e.opaque([]byte(exportPath))
		e.bool(false) // no group list
		e.bool(false) // end of exports
		return e.b
	default:
		return accepted(c.xid, acceptProcUnavail).b
	}
}
