package nfsfront

import "git.buetow.org/homelabfs/internal/fsapi"

// File handles carry the object identity only, so they stay valid across a
// daemon restart and across renames. Layout: "HFS" 0x01, Home, Allocation.
// Home is the object's volume. The allocation is a random 122-bit UUID that
// the service checks only against live allocations, so it is not reused in
// practice (a collision is probabilistic, not excluded): it also names the
// object incarnation, and a deleted object's handle stays stale. On a volume
// with transactions whose files end with their last name it is the next ID of
// a row instead (normalnode/operation_ids.go), so it is no secret. No node,
// server instance, session or credential is in a handle.
//
// With Config.Generation the layout is "HFS" 0x02, Home, Allocation,
// Generation, and no other handle is valid: after a rollback the volume and
// its objects live on, but what a client wrote before must not come back.
const (
	handleSize      = 4 + 16 + 16
	generationBytes = 16
)

var (
	handleMagic           = [4]byte{'H', 'F', 'S', 1}
	generationHandleMagic = [4]byte{'H', 'F', 'S', 2}
)

func encodeHandle(id fsapi.ObjectID) []byte {
	b := make([]byte, 0, handleSize+generationBytes)
	b = append(b, handleMagic[:]...)
	b = append(b, id.Home[:]...)
	return append(b, id.Allocation[:]...)
}

// handleOf is the handle that this server gives for id.
func (s *Server) handleOf(id fsapi.ObjectID) []byte {
	b := encodeHandle(id)
	if g := s.c.Generation; g.Valid() {
		copy(b, generationHandleMagic[:])
		b = append(b, g[:]...)
	}
	return b
}

// handleBytes is the length of every handle of this server.
func (s *Server) handleBytes() int {
	if s.c.Generation.Valid() {
		return handleSize + generationBytes
	}
	return handleSize
}

// parseHandle reads a handle of either layout. The generation is zero for one
// without.
func parseHandle(fh []byte) (id fsapi.ObjectID, generation fsapi.UUID, ok bool) {
	switch {
	case len(fh) == handleSize && [4]byte(fh) == handleMagic:
	case len(fh) == handleSize+generationBytes && [4]byte(fh) == generationHandleMagic:
		if generation = fsapi.UUID(fh[handleSize:]); !generation.Valid() {
			return id, generation, false
		}
	default:
		return id, generation, false
	}
	copy(id.Home[:], fh[4:20])
	copy(id.Allocation[:], fh[20:handleSize])
	return id, generation, id.Valid()
}

// decodeHandle accepts well-formed handles of this server's generation. A
// handle of another volume is well formed but stale here; Server.local refuses
// it before dispatch.
func (s *Server) decodeHandle(fh []byte) (fsapi.ObjectID, bool) {
	id, generation, ok := parseHandle(fh)
	return id, ok && generation == s.c.Generation
}

// superseded reports a well-formed handle of another generation, or of none,
// at a server that has one. It is stale. A server without a generation knows
// only its own layout, and every other handle is malformed to it.
func (s *Server) superseded(fh []byte) bool {
	_, generation, ok := parseHandle(fh)
	return ok && s.c.Generation.Valid() && generation != s.c.Generation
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
		e.opaque(s.handleOf(s.exportRoot()))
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
