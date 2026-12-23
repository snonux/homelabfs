package segment

import (
	"context"
	"errors"
	"fmt"
	"io"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// ErrReleased reports a cursor that a trim or a resync install left below the
// source's base: the frames it wants are not part of the suffix any more.
// Take a new cursor.
var ErrReleased = errors.New("origin cursor below the released base")

// OriginCursor streams exact original frames forward across instances for
// catch-up delivery. It reads only the verified prefix and never advances any
// delivery, durability or retention frontier; callers own those decisions.
type OriginCursor struct {
	source *OriginSource
	next   uint64
	last   record.NormalRef
}

// Cursor returns a forward cursor. A nil after starts at sequence 1, or at the
// authoritative anchor's first sequence once anchored; otherwise after must
// name an exact verified suffix frame (stream, sequence and hash), and the
// cursor resumes at the following sequence.
func (s *OriginSource) Cursor(ctx context.Context, after *record.NormalRef) (*OriginCursor, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := &OriginCursor{source: s, next: s.first}
	if after == nil {
		return c, nil
	}
	if _, err := s.readRef(ctx, *after); err != nil {
		return nil, fmt.Errorf("origin cursor resume: %w", err)
	}
	c.next, c.last = after.Sequence+1, *after
	return c, nil
}

// Next returns the next exact frame and its reference. It returns io.EOF when
// the cursor has caught up with the verified prefix; later appends make Next
// continue from the same position. After a Reopen that moved the base past the
// cursor it returns ErrReleased.
func (c *OriginCursor) Next(ctx context.Context) ([]byte, record.NormalRef, error) {
	s := c.source
	s.mu.Lock()
	defer s.mu.Unlock()
	if c.next < s.first {
		return nil, record.NormalRef{}, ErrReleased
	}
	if c.next >= s.next {
		return nil, record.NormalRef{}, io.EOF
	}
	data, err := s.readFile(ctx, originName(c.next), 200, record.MaxFrame)
	if err != nil {
		return nil, record.NormalRef{}, err
	}
	ref, err := record.NormalReference(data)
	if err != nil {
		return nil, record.NormalRef{}, err
	}
	if ref.Stream != s.stream || ref.Sequence != c.next {
		return nil, record.NormalRef{}, fmt.Errorf("origin cursor identity: %w", ErrCorrupt)
	}
	c.next++
	c.last = ref
	return data, ref, nil
}

// Position returns the last delivered (or resumed-after) exact reference; it is
// zero before the first frame of a cursor started at the beginning.
func (c *OriginCursor) Position() record.NormalRef { return c.last }
