package normalnode

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/delivery"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/retention"
)

// ownEvidencePins keeps the frames of this node's own stream that its next
// lifetime reads back from it (task fb5; 105 "Not done" 10):
//
//   - for each foreign stream, the checkpoint a restarting Receiver takes as
//     its latest (receiver.noteCheckpoint, without the authority check, which
//     only keeps more). Without it a copy that lost frames opens as merely
//     short, not LOST, though their creator may have released them on it;
//   - every ReplicaPolicy frame, from the first one: a chain is verified from
//     its first frame, and no checkpoint can name a policy yet (RC22);
//   - every record of the snapshot barrier, from the first one: the next
//     lifetime reads them into the record book (book.Scan). The book saves a
//     record after the stream has it and only retries a save that failed, so
//     this may be the only copy.
//
// The archive does not replace them: the receiver reads only its own stream.
// They are recovery evidence, so their floor is RECOVERY's.
func ownEvidencePins(ctx context.Context, self record.UUID, stream record.OriginStream, frames []delivery.Frame, src *segment.OriginSource) ([]retention.Pin, error) {
	latest := map[record.OriginStream]ownCheckpoint{}
	var policies, snapshots uint64
	for _, f := range frames { // ascending within the stream
		if f.Ref.Stream != stream {
			continue
		}
		if f.Ref.Kind == record.NormalReplicaPolicyKind && policies == 0 {
			policies = f.Ref.Sequence
		}
		if f.Ref.Kind >= record.NormalSnapshotBarrierKind && f.Ref.Kind <= record.NormalBackupReleaseKind && snapshots == 0 {
			snapshots = f.Ref.Sequence
		}
		if f.Ref.Kind != record.NormalFrontierKind {
			continue
		}
		data, err := src.Read(ctx, f.Ref)
		if err != nil {
			return nil, fmt.Errorf("retention: own checkpoint %d: %w", f.Ref.Sequence, err)
		}
		r, err := record.DecodeNormal(data)
		if err != nil {
			return nil, fmt.Errorf("retention: own checkpoint %d: %w", f.Ref.Sequence, err)
		}
		c, err := receiver.ValidateCheckpoint(r)
		if err != nil || r.Creator.Node != self {
			continue // no evidence to a receiver either
		}
		if old, ok := latest[c.Stream]; ok && old.launch == r.Creator && c.Durable < old.durable {
			continue
		}
		latest[c.Stream] = ownCheckpoint{sequence: f.Ref.Sequence, durable: c.Durable, launch: r.Creator}
	}
	var out []retention.Pin
	if policies != 0 {
		out = append(out, retention.Pin{Category: retention.CategoryRecovery, Stream: stream, From: policies, ID: "replica policy chain"})
	}
	if snapshots != 0 {
		out = append(out, retention.Pin{Category: retention.CategoryRecovery, Stream: stream, From: snapshots, ID: "snapshot barrier records"})
	}
	for s, c := range latest {
		out = append(out, retention.Pin{Category: retention.CategoryRecovery, Stream: stream, From: c.sequence, ID: "receiver checkpoint of origin " + s.Origin.String()})
	}
	slices.SortFunc(out, func(a, b retention.Pin) int { return cmp.Or(cmp.Compare(a.From, b.From), cmp.Compare(a.ID, b.ID)) })
	return out, nil
}

type ownCheckpoint struct {
	sequence, durable uint64
	launch            record.Launch
}
