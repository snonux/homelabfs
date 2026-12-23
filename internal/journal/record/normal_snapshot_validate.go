package record

import (
	"slices"
	"strings"
)

func validateSnapshotBarrier(v SnapshotBarrier) error {
	isCut := v.Phase == SnapshotCutTaken
	switch {
	case (v.Previous == nil) != (v.Phase == SnapshotRequested):
		return failure("snapshot barrier: Previous is absent exactly for REQUESTED")
	case v.Previous != nil && v.Previous.Kind != NormalSnapshotBarrierKind:
		return failure("snapshot barrier: Previous names another kind")
	case (v.Checkpoint != nil) != isCut || (len(v.Cuts) > 0) != isCut || (len(v.Floors) > 0) != isCut:
		return failure("snapshot barrier: Checkpoint, Cuts and Floors are present exactly on CUT")
	case (len(v.Acks) > 0) != (v.Phase == SnapshotReleased) || !refKinds(v.Acks, NormalSnapshotHoldAckKind):
		return failure("snapshot barrier: hold-acks are present exactly on RELEASED")
	case (v.Reason != 0) != (v.Phase == SnapshotAborted):
		return failure("snapshot barrier: a reason is present exactly on ABORTED")
	}
	return nil
}

func validateSnapshotHoldAck(v SnapshotHoldAck) error {
	if v.Barrier.Kind != NormalSnapshotBarrierKind || !datasetName(v.Dataset) || v.Snapshot != v.Dataset+"@"+v.HoldTag {
		return failure("snapshot hold-ack: barrier kind, dataset or snapshot name")
	}
	return nil
}

// datasetName applies the allowlist rule: no '@', '#' or NUL.
func datasetName(s string) bool { return s != "" && !strings.ContainsAny(s, "@#\x00") }

func validateBackupRelease(v BackupRelease) error {
	valid := v.Barrier.Kind == NormalSnapshotBarrierKind && (v.Previous == nil || v.Previous.Kind == NormalBackupReleaseKind)
	switch v.Mode {
	case ReleaseReplace:
		valid = valid && v.SetDigest != nil && v.Inventory != nil && len(v.Installed) > 0 && slices.Equal(v.Installed, v.Released) && v.Approval == nil && v.Previous == nil
	case ReleaseDiscard:
		valid = valid && v.Approval != nil && v.SetDigest == nil && len(v.Installed) == 0 && v.Previous == nil
	case ReleaseRetire:
		valid = valid && v.Previous != nil && v.Approval != nil && len(v.Installed) == 0
	}
	if !valid {
		return failure("backup release: field rules of its mode")
	}
	return nil
}

// snapshotContext binds a record of kinds 24 to 26 to its set (the operation
// is the set) and to its position: what it names in its own stream comes
// before it. Names in earlier streams are the reader's to resolve.
func snapshotContext(r NormalRecord) error {
	var set UUID
	var refs []NormalRef
	switch p := r.Payload.(type) {
	case SnapshotBarrier:
		set, refs = p.Set, slices.Clone(p.Acks)
		if p.Previous != nil {
			refs = append(refs, *p.Previous)
		}
	case SnapshotHoldAck:
		set, refs = p.Set, []NormalRef{p.Barrier}
	case BackupRelease:
		set, refs = p.Set, []NormalRef{p.Barrier}
		if p.Previous != nil {
			refs = append(refs, *p.Previous)
		}
	}
	if r.Operation != set || slices.ContainsFunc(refs, func(n NormalRef) bool {
		return n.Stream.Cluster != r.Stream.Cluster || n.Stream == r.Stream && n.Sequence >= r.Sequence
	}) {
		return failure("snapshot record set/position binding")
	}
	return nil
}

func validSnapshotAsk(v SnapshotAsk) bool {
	return (len(v.Body) > 0) == (v.Op != SnapshotFetch) && (v.Item != 0) == (v.Op == SnapshotStore)
}

func validSnapshotAnswer(v SnapshotAnswer) bool {
	return (len(v.Body) > 0) == (v.Item != 0) && (v.Item == 0 || v.State == SnapshotOK)
}
