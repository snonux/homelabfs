// Package nfsfront is the first slice of the NFSv3 front end (task 455,
// NFS1, docs/NFS-guest-path.md). It answers NFSv3 and MOUNT v3 over TCP
// directly over fsapi.Filesystem: NULL, MNT, GETATTR, LOOKUP, ACCESS, READ,
// WRITE, CREATE, COMMIT, FSINFO, plus FSSTAT and PATHCONF, which Linux asks
// for while mounting. Other procedures answer NFS3ERR_NOTSUPP.
//
// It is off by default: the zero Config is refused, nothing in the daemon
// imports this package, and only the cmd/hfs-nfs1-dev entry point starts it.
// The daemon configuration key belongs to NFS5.
//
// Every WRITE is answered FILE_SYNC, and only after the service completed
// the write and a FileDurability sync. File handles hold the stable ObjectID,
// so they survive restarts. The ONC RPC and XDR code is our own; the reasons
// are in docs/NFS1-result.md.
package nfsfront
