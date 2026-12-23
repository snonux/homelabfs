package segment

import (
	"context"
	"errors"
	"fmt"
	"io/fs"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// HasOriginFrame reports whether the exact frame ref is in its stream, after a
// write that failed: no writer may put a frame at that position any more. It
// lists the directory and reads that one file, read-only. A partial last
// frame, and another frame at the position, are a no.
//
// A stream without a directory never had a frame. Every other file that is
// missing where one is expected is an error, never a no: a trim may have
// removed it. So is a position below the stream's retained frames. What is
// there may not be durable yet.
func HasOriginFrame(ctx context.Context, backend Backend, ref record.NormalRef) (bool, error) {
	s, err := newOriginSource(backend, ref.Stream, OriginLimits{})
	if err != nil {
		return false, err
	}
	if _, err := backend.Stat(ctx, OriginDirectory(ref.Stream)); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	layout, err := s.discover(ctx)
	if err != nil {
		return false, err
	}
	p := originPlan{first: 1}
	if err := s.readAnchors(ctx, layout.anchors, &p); err != nil {
		return false, err
	}
	if n := len(p.anchors); n > 0 {
		p.first = p.anchors[n-1].First
	}
	switch {
	case ref.Sequence < p.first:
		return false, fmt.Errorf("origin frame %d is below the retained ones from %d", ref.Sequence, p.first)
	case ref.Sequence > layout.highFrame:
		return false, nil
	}
	data, err := s.readFile(ctx, originName(ref.Sequence), 0, record.MaxFrame)
	if err != nil {
		return false, err
	}
	if ref.Sequence == layout.highFrame && partialNormalFrame(data) {
		return false, nil
	}
	at, err := record.NormalReference(data)
	if err == nil && (at.Stream != ref.Stream || at.Sequence != ref.Sequence) {
		err = fmt.Errorf("origin source identity: %w", ErrCorrupt)
	}
	return err == nil && at == ref, err
}
