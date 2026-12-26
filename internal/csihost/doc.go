// Package csihost is the host side of CSI publication for one or more views of
// one volume (task sa5, zb5, docs/spec/CSI.md): the csihostapi.Backend over the
// host's stage records, the shared claim and each view's NFS front end.
//
// It decides when the export serves. The front end's authority is granted only
// for a complete stage whose claim was checked in this daemon lifetime, and the
// claim is released only after that authority was revoked and its domain closed.
//
//	stage record              checked   the export answers
//	any                       not yet   JUKEBOX
//	any                       refused   IO: another worker's claim, or one that contradicts the records
//	none, claiming, ending    yes       IO: nothing may be mounted under it any more, or yet
//	staged                    yes       served
//
// Nothing starts it unless the daemon's nfs_csi key is set.
package csihost
