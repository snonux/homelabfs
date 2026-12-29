// Package snapshot holds the SN09 representation of the snapshot barrier,
// hold and release protocol of docs/spec/Backup-policy.md ("Barrier, hold and
// release protocol (SN08 addendum)"): the names and codecs of the normal3 kinds
// 24 SnapshotBarrier, 25 SnapshotHoldAck and 26 BackupRelease, the pin rule
// that derives a set's SNAPSHOT and BACKUP pins from those records, and the
// canonical JSON codecs of the recovery-set inventory manifest, its seal and
// the external transfer inventory.
//
// The payload types and their wire rules are HFSNREC 3.4 kinds of
// internal/journal/record; this package names them for the barrier code.
//
// Encoding proves byte shape only. The barrier machine in
// internal/snapshot/barrier enforces the per-set chain rules, and nothing
// here creates a snapshot, a hold or a restore, or grants authority. The hold
// tool, which does create snapshots and holds, is internal/snapshot/zfshold.
package snapshot
