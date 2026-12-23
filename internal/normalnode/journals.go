package normalnode

import (
	"context"
	"errors"
	"io"
	"os"
	"path"
	"strings"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/origin"
)

// SegmentJournals is the production Journals: each origin stream is a
// verified segment.OriginSource under its OriginDirectory on Backend. Open
// creates and syncs the private parents, opens (and fully verifies) the
// source and counts its frames for the next free position.
type SegmentJournals struct {
	Backend segment.Backend
	Limits  segment.Limits
}

// Open implements Journals.
func (j SegmentJournals) Open(ctx context.Context, stream record.OriginStream) (origin.Source, uint64, error) {
	if err := makeOriginDirectory(ctx, j.Backend, stream); err != nil {
		return nil, 0, err
	}
	src, err := segment.OpenOriginSource(ctx, j.Backend, stream, j.Limits)
	if err != nil {
		return nil, 0, err
	}
	cursor, err := src.Cursor(ctx, nil)
	if err != nil {
		return nil, 0, err
	}
	next := uint64(1)
	for {
		if _, _, err := cursor.Next(ctx); errors.Is(err, io.EOF) {
			return src, next, nil
		} else if err != nil {
			return nil, 0, err
		}
		next++
	}
}

// makeOriginDirectory creates stream's directory and its parents, each synced
// into its own parent.
func makeOriginDirectory(ctx context.Context, backend segment.Backend, stream record.OriginStream) error {
	dir := "."
	for _, part := range strings.Split(segment.OriginDirectory(stream), "/") {
		next := path.Join(dir, part)
		if err := backend.Mkdir(ctx, next, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		if err := backend.SyncDir(ctx, dir); err != nil {
			return err
		}
		dir = next
	}
	return nil
}
