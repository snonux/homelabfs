package nfsfront

import (
	"errors"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// nfsstat3 values (RFC 1813 section 2.6) used by this slice.
const (
	nfs3OK             = 0
	nfs3ErrPerm        = 1 // only SETATTR refused by the owner rule (Result.NotOwner)
	nfs3ErrNoEnt       = 2
	nfs3ErrIO          = 5
	nfs3ErrAcces       = 13
	nfs3ErrExist       = 17
	nfs3ErrXDev        = 18
	nfs3ErrNotDir      = 20
	nfs3ErrIsDir       = 21
	nfs3ErrInval       = 22
	nfs3ErrNoSpc       = 28
	nfs3ErrROFS        = 30
	nfs3ErrMLink       = 31
	nfs3ErrNameLong    = 63
	nfs3ErrNotEmpty    = 66
	nfs3ErrDQuot       = 69
	nfs3ErrStale       = 70
	nfs3ErrBadHandle   = 10001
	nfs3ErrNotSupp     = 10004
	nfs3ErrServerFault = 10006
	nfs3ErrJukebox     = 10008
)

// statusTable maps every fsapi.Errno explicitly. Unavailable and Interrupted
// answer JUKEBOX: the client waits and retries, so no stale answer is given
// while the service is not serving. A service that refuses for good (blocked
// volume) never reaches this as Unavailable: Server.final turns it into IO,
// or NoSpace for a write, because JUKEBOX would be retried without end (task
// 565). Busy and WouldBlock have no NFSv3 code and are not transient in
// general, so they answer IO instead of a retry loop.
var statusTable = map[fsapi.Errno]uint32{
	fsapi.OK:           nfs3OK,
	fsapi.Invalid:      nfs3ErrInval,
	fsapi.NotFound:     nfs3ErrNoEnt,
	fsapi.Exists:       nfs3ErrExist,
	fsapi.Permission:   nfs3ErrAcces,
	fsapi.ReadOnlyFS:   nfs3ErrROFS,
	fsapi.NotDirectory: nfs3ErrNotDir,
	fsapi.IsDirectory:  nfs3ErrIsDir,
	fsapi.NotEmpty:     nfs3ErrNotEmpty,
	fsapi.CrossDevice:  nfs3ErrXDev,
	fsapi.Unsupported:  nfs3ErrNotSupp,
	fsapi.NoSpace:      nfs3ErrNoSpc,
	fsapi.Quota:        nfs3ErrDQuot,
	fsapi.IO:           nfs3ErrIO,
	fsapi.Unavailable:  nfs3ErrJukebox,
	fsapi.Stale:        nfs3ErrStale,
	fsapi.Interrupted:  nfs3ErrJukebox,
	fsapi.Busy:         nfs3ErrIO,
	fsapi.WouldBlock:   nfs3ErrIO,
	fsapi.TooManyLinks: nfs3ErrMLink,
	fsapi.NameTooLong:  nfs3ErrNameLong,
}

// statusOf maps a dispatch or result error. Anything that is not a known
// fsapi.Errno fails closed as SERVERFAULT, never as success.
func statusOf(err error) uint32 {
	if err == nil {
		return nfs3OK
	}
	var code fsapi.Errno
	if !errors.As(err, &code) {
		return nfs3ErrServerFault
	}
	if s, ok := statusTable[code]; ok {
		return s
	}
	return nfs3ErrServerFault
}

// objectStatus maps an error for an operation addressed by file handle: a
// handle whose object no longer exists is STALE, not NOENT.
func objectStatus(err error) uint32 {
	if s := statusOf(err); s != nfs3ErrNoEnt {
		return s
	}
	return nfs3ErrStale
}
