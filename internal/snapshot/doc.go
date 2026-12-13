// Package snapshot holds the SN09 representation of the snapshot barrier,
// hold and release protocol of docs/spec/Backup-policy.md ("Barrier, hold and
// release protocol (SN08 addendum)"): the payload codecs of the normal3 kinds
// 24 SnapshotBarrier, 25 SnapshotHoldAck and 26 BackupRelease, the pin rule
// that derives a set's SNAPSHOT and BACKUP pins from those records, and the
// canonical JSON codecs of the recovery-set inventory manifest, its seal and
// the external transfer inventory.
//
// The payload bodies use the HFSNREC field encoding (big-endian integers, u32
// counts and lengths, a presence byte for optional fields, sorted unique
// sets) and embed record.NormalCut bytes exactly as internal/journal/record
// encodes them. Registering kinds 24 to 26 in the HFSNREC union (the
// NormalRef kind enum, the payload dispatch and the next free minor) is
// deferred to the wiring task, so record.DecodeNormal still refuses them as
// unknown kinds; see docs/spec/Normal-format.md, kind registry.
//
// Encoding proves byte shape only. The barrier machine in
// internal/snapshot/barrier enforces the per-set chain rules, and nothing
// here creates a snapshot, a hold or a restore, or grants authority.
package snapshot
