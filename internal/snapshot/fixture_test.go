package snapshot

import (
	"crypto/sha256"

	"git.buetow.org/homelabfs/internal/journal/record"
)

func id(b byte) record.UUID {
	var u record.UUID
	for i := range u {
		u[i] = b
	}
	return u
}

func hash(b byte) record.Hash {
	var h record.Hash
	for i := range h {
		h[i] = b
	}
	return h
}

func launch(n byte) record.Launch { return record.Launch{Node: id(n), Incarnation: id(n + 0x40)} }

func stream(origin byte) record.OriginStream {
	return record.OriginStream{Cluster: id(0xc1), Volume: id(0xf1), Generation: id(0x22), Configuration: id(0x33), Epoch: 1, Origin: id(origin), Journal: id(origin + 0x80)}
}

func ref(origin byte, seq uint64, kind uint16) record.NormalRef {
	return record.NormalRef{Stream: stream(origin), Sequence: seq, Creator: launch(origin), Kind: kind, SHA256: sha256.Sum256([]byte{origin, byte(seq), byte(kind)})}
}

func ptr[T any](v T) *T { return &v }

func cut() record.NormalCut {
	return record.NormalCut{Volume: id(0xf1), Selected: record.SelectedRef{
		Slot:        record.OrderedSlot{Authority: hash(0xaa), Sequencer: launch(0x0a), Serial: 2},
		Certificate: ref(0x0a, 6, record.NormalSelectionKind)}}
}

func requested() Barrier {
	return Barrier{Closure: id(0xc2), Set: id(0x5e), Phase: PhaseRequested, Request: hash(0x01), Allowlist: hash(0x02),
		Plan: hash(0x03), Authority: hash(0xaa), GateMS: 15000, CutMS: 15000, HoldMS: 60000}
}

func cutRecord() Barrier {
	b := requested()
	b.Phase = PhaseCut
	b.Previous = ptr(ref(0x0a, 3, BarrierKind))
	b.Checkpoint = ptr(hash(0x0c))
	b.Cuts = []record.NormalCut{cut()}
	b.Floors = []Floor{{Stream: stream(0x0a), Floor: 1}, {Stream: stream(0x0c), Floor: 1}}
	return b
}

func releasedRecord() Barrier {
	b := requested()
	b.Phase = PhaseReleased
	b.Previous = ptr(ref(0x0a, 4, BarrierKind))
	b.Acks = []record.NormalRef{ref(0x0a, 5, HoldAckKind), ref(0x0a, 6, HoldAckKind)}
	return b
}

func abortedRecord() Barrier {
	b := requested()
	b.Phase = PhaseAborted
	b.Previous = ptr(ref(0x0a, 4, BarrierKind))
	b.Reason = ReasonHoldTimeout
	return b
}

func holdAck() HoldAck {
	return HoldAck{Closure: id(0xc2), Set: id(0x5e), Node: id(0x0a), Barrier: ref(0x0a, 4, BarrierKind),
		Dataset: "hfsdata0/data/hfs-run-7/vol1", DatasetGUID: 11, Snapshot: "hfsdata0/data/hfs-run-7/vol1@hfs_canary_7_set",
		SnapshotGUID: 12, CreateTXG: 13, HoldTag: "hfs_canary_7_set", Holder: "zfs-tool", Entry: hash(0xee)}
}

func replace() BackupRelease {
	floors := []Floor{{Stream: stream(0x0a), Floor: 1}}
	return BackupRelease{Closure: id(0xc2), Set: id(0x5e), Mode: ModeReplace, Barrier: ref(0x0a, 7, BarrierKind),
		SetDigest: ptr(hash(0x5d)), Inventory: &InventoryRef{Sequence: 3, Digest: hash(0x1d)}, Released: floors, Installed: floors}
}
