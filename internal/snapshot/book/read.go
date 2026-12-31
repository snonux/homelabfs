package book

import (
	"context"
	"errors"
	"io/fs"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// Kept is what a book file has.
type Kept struct {
	Frames    [][]byte // the records, as they are in the journal of their sequencer
	Decisions []any    // record.SnapshotDecision and record.SnapshotReleaseDecision
	Epoch     uint64   // the highest one of a pair that this node was part of
}

// Read gives what the file name has, for a reader of a node that does not run. It makes no file and leaves a torn tail where it is: that
// is an append that nobody was told of. Without the file there is nothing.
func Read(ctx context.Context, disk segment.Backend, name string, self record.Launch, cluster, volume record.UUID) (k Kept, err error) {
	if _, err := disk.Stat(ctx, name); errors.Is(err, fs.ErrNotExist) {
		return k, nil
	}
	b, err := Open(ctx, disk, name, self, cluster, volume)
	if err != nil {
		return k, err
	}
	defer func() { err = errors.Join(err, b.Close()) }()
	k.Epoch = b.pair.epoch
	for _, i := range b.items {
		switch i.kind {
		case record.SnapshotItemRecord:
			k.Frames = append(k.Frames, i.body)
		case record.SnapshotItemReleaseDecision:
			d, err := record.DecodeSnapshotReleaseDecision(i.body)
			if err != nil {
				return k, err
			}
			k.Decisions = append(k.Decisions, d)
		default:
			d, err := record.DecodeSnapshotDecision(i.body)
			if err != nil {
				return k, err
			}
			k.Decisions = append(k.Decisions, d)
		}
	}
	return k, nil
}
