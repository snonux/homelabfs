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
//
// present holds the latest checkpoints of the own stream of this lifetime, when
// stream is one of an earlier lifetime; see withoutSuperseded.
func ownEvidencePins(ctx context.Context, self record.UUID, stream record.OriginStream, frames []delivery.Frame, src *segment.OriginSource, present map[record.OriginStream]ownCheckpoint) ([]retention.Pin, error) {
	latest, err := ownCheckpoints(ctx, self, stream, frames, src)
	if err != nil {
		return nil, err
	}
	var out []retention.Pin
	pin := func(from uint64, id string) {
		out = append(out, retention.Pin{Category: retention.CategoryRecovery, Stream: stream, From: from, ID: id})
	}
	first := func(id string, is func(kind uint16) bool) { // frames ascend within the stream
		if i := slices.IndexFunc(frames, func(f delivery.Frame) bool { return f.Ref.Stream == stream && is(f.Ref.Kind) }); i >= 0 {
			pin(frames[i].Ref.Sequence, id)
		}
	}
	first("replica policy chain", func(kind uint16) bool { return kind == record.NormalReplicaPolicyKind })
	first("snapshot barrier records", func(kind uint16) bool {
		return kind >= record.NormalSnapshotBarrierKind && kind <= record.NormalBackupReleaseKind
	})
	for s, c := range withoutSuperseded(latest, present) {
		pin(c.sequence, "receiver checkpoint of origin "+s.Origin.String())
	}
	slices.SortFunc(out, func(a, b retention.Pin) int { return cmp.Or(cmp.Compare(a.From, b.From), cmp.Compare(a.ID, b.ID)) })
	return out, nil
}

// ownCheckpoints returns the latest valid checkpoint of each foreign stream in
// stream, an own one held in src.
func ownCheckpoints(ctx context.Context, self record.UUID, stream record.OriginStream, frames []delivery.Frame, src *segment.OriginSource) (map[record.OriginStream]ownCheckpoint, error) {
	latest := map[record.OriginStream]ownCheckpoint{}
	for _, f := range frames { // ascending within the stream
		if f.Ref.Stream != stream || f.Ref.Kind != record.NormalFrontierKind {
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
	return latest, nil
}

type ownCheckpoint struct {
	sequence, durable uint64
	launch            record.Launch
}

// withoutSuperseded returns those checkpoints of an earlier own stream that the
// present own stream does not replace. The next lifetime finds both streams
// among its earlier ones and takes the highest checkpoint of each foreign stream
// (receiver.scanEarlier), so one as high in the present stream proves as much.
// That one is durable, since an append syncs it, and pinned by its own stream's
// pass. A lower one replaces nothing: the copy lost frames since.
func withoutSuperseded(earlier, present map[record.OriginStream]ownCheckpoint) map[record.OriginStream]ownCheckpoint {
	out := map[record.OriginStream]ownCheckpoint{}
	for s, c := range earlier {
		if now, ok := present[s]; !ok || now.durable < c.durable {
			out[s] = c
		}
	}
	return out
}
