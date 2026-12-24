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
//   - the records of the snapshot barrier, from the first one on that the
//     node's record book does not hold durably (task qb5): the next lifetime
//     reads them into the book (book.Scan). The book saves a record after the
//     stream has it and only retries a save that failed, so this may be the only
//     copy. Without a book to ask, from the first one on.
//
// The archive does not replace them: the receiver reads only its own stream.
// They are recovery evidence, so their floor is RECOVERY's.
//
// other is what this node holds outside stream; it lets some of these go.
func ownEvidencePins(ctx context.Context, self record.UUID, stream record.OriginStream, frames []delivery.Frame, src *segment.OriginSource, other elsewhere) ([]retention.Pin, error) {
	latest, err := ownCheckpoints(ctx, self, stream, frames, src)
	if err != nil {
		return nil, err
	}
	var out []retention.Pin
	pin := func(from uint64, id string) {
		out = append(out, retention.Pin{Category: retention.CategoryRecovery, Stream: stream, From: from, ID: id})
	}
	if refs := refsOf(frames, stream, record.NormalReplicaPolicyKind, record.NormalReplicaPolicyKind); len(refs) > 0 {
		pin(refs[0].Sequence, "replica policy chain")
	}
	if refs := refsOf(frames, stream, record.NormalSnapshotBarrierKind, record.NormalBackupReleaseKind); len(refs) > 0 {
		held := 0
		if other.records != nil {
			held = max(0, other.records.Durable(ctx, refs))
		}
		if held < len(refs) {
			pin(refs[held].Sequence, "snapshot barrier records")
		}
	}
	for s, c := range withoutSuperseded(latest, other.checkpoints) {
		pin(c.sequence, "receiver checkpoint of origin "+s.Origin.String())
	}
	slices.SortFunc(out, func(a, b retention.Pin) int { return cmp.Or(cmp.Compare(a.From, b.From), cmp.Compare(a.ID, b.ID)) })
	return out, nil
}

// refsOf returns stream's frames of the kinds from first to last, in order.
func refsOf(frames []delivery.Frame, stream record.OriginStream, first, last uint16) (out []record.NormalRef) {
	for _, f := range frames { // ascending within the stream
		if f.Ref.Stream == stream && first <= f.Ref.Kind && f.Ref.Kind <= last {
			out = append(out, f.Ref)
		}
	}
	return out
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

// elsewhere is own evidence that lies outside the stream that a pass looks at.
type elsewhere struct {
	// checkpoints are the latest ones of the own stream of this lifetime, when
	// the pass looks at one of an earlier lifetime; see withoutSuperseded.
	checkpoints map[record.OriginStream]ownCheckpoint
	records     SnapshotRecords // nil: the stream may hold the only copy
}

// SnapshotRecords is the node's durable copy of the records of the snapshot
// barrier (book.Book). Durable returns how many of refs, from the first on, it
// holds synced and byte for byte. It must not wait for the own stream or for a
// session. What it held once it holds for good: the book notes, before it answers,
// that these may be trimmed, and a later start without them is refused service.
type SnapshotRecords interface {
	Durable(ctx context.Context, refs []record.NormalRef) int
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
