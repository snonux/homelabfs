// Package csiintegration has only tests: the CSI driver, the host publication API
// and the real daemon under nfs-supervise, joined by a Linux NFS mount (task xa5).
// They are the cases K01 to K05 of docs/spec/CSI.md, on synthetic volumes.
//
// They are skipped unless HFS_CSI_NFS=1 and need root, an NFS client, mount.nfs,
// nft and ip. tools/integration/csi-nfs.sh runs them and writes a result file. No
// command imports this package.
package csiintegration
