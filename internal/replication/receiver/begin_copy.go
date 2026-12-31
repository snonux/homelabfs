package receiver

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// journal is a segment.OriginSource, or one that several share.
type journal interface {
	Cursor(ctx context.Context, after *record.NormalRef) (*segment.OriginCursor, error)
	Append(ctx context.Context, data []byte) (record.NormalRef, error)
}

// BeginsWith gives j these first frames, synced. An earlier try may have written some of them; any other frame there is refused.
func BeginsWith(ctx context.Context, j journal, frames ...[]byte) error {
	cursor, err := j.Cursor(ctx, nil)
	if err != nil {
		return err
	}
	has := 0
	for ; has < len(frames); has++ {
		raw, _, err := cursor.Next(ctx)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil || !bytes.Equal(raw, frames[has]) {
			return errors.Join(fmt.Errorf("frame %d of the journal is another one", has+1), err)
		}
	}
	for _, raw := range frames[has:] {
		if _, err := j.Append(ctx, raw); err != nil {
			return err
		}
	}
	return nil
}

// BeginCopy makes frames the first ones of this node's copy of the journal that they are of. It is for a node whose receiver is not open, and
// for frames that this node has from elsewhere, proven: the receiver takes no others than these for that journal later.
func BeginCopy(ctx context.Context, b segment.Backend, limits segment.OriginLimits, frames ...[]byte) error {
	if len(frames) == 0 {
		return nil
	}
	ref, err := record.NormalReference(frames[0])
	if err != nil {
		return err
	}
	if err := mkdirAll(ctx, b, replicaDirectory(ref.Stream)); err != nil {
		return err
	}
	j, err := segment.OpenRollingOriginSource(ctx, replicaBackend{b}, ref.Stream, limits)
	if err != nil {
		return err
	}
	return BeginsWith(ctx, j, frames...)
}
