// Package nfsfront is the first slice of the NFSv3 front end (task 455,
// NFS1, docs/NFS-guest-path.md). It answers NFSv3 and MOUNT v3 over TCP
// directly over fsapi.Filesystem: NULL, MNT, GETATTR, LOOKUP, ACCESS, READ,
// WRITE, CREATE, COMMIT, FSINFO, plus FSSTAT and PATHCONF, which Linux asks
// for while mounting. Other procedures answer NFS3ERR_NOTSUPP.
//
// It is off by default: the zero Config is refused. The cmd/hfs-nfs1-dev
// entry point starts it, and the daemon only through its nfs-serve command
// with the NFS keys set (task 855, NFS5, internal/daemoncli/nfskeys.go).
//
// Every WRITE is answered FILE_SYNC, and only after the service completed
// the write and a FileDurability sync. File handles hold the stable ObjectID,
// so they survive restarts. The ONC RPC and XDR code is our own; the reasons
// are in docs/NFS1-result.md.
//
// A Server can export a read-only or subtree view of the volume, and a
// ViewSet runs one Server per view (task oa5, view.go), each gated by its
// own claim source (task pa5, claim.go). All are unused by the daemon; the
// zero View is the whole volume, read-write, and no claim source is no gate.
//
// ObjectMode is the separate whole-volume M1 subset for a fresh disposable
// volume. Only NULL, MNT, GETATTR, unreferenced LOOKUP, guarded CREATE,
// READ, WRITE and COMMIT are implemented. The service receives object IDs
// and the caller's credentials without local references or opens. Serve
// requires an explicit ObjectObserver and a private uncached lab handshake
// with a positive receipt for each reply. A missing receipt after dispatch
// prevents handover. The daemon must supply one observation gate shared
// by both endpoints. A kernel client cannot use this listener.
package nfsfront
