package promise

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"

	"git.buetow.org/homelabfs/internal/ctxlock"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Holds reports whether exactly the promise body is on disk for a volume, also
// below a higher one, and binds this Store. It reads the file again. An error,
// damage included, is no answer, and nor is the end of ctx while somebody else writes.
func (s *Store) Holds(ctx context.Context, l Lineage, body []byte) (bool, error) {
	p, err := record.DecodeTransitionPromise(body)
	if err != nil {
		return false, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if err := ctxlock.Lock(ctx, &s.mu); err != nil {
		return false, fmt.Errorf("promise: nothing was looked at: %w", err)
	}
	defer s.mu.Unlock()
	if err := s.usable(); err != nil {
		return false, err
	}
	v := s.volumes[l]
	if v == nil {
		return false, nil
	}
	if v.quarantined != nil {
		return false, v.quarantined
	}
	if e, t := v.floor.Effective(); e < p.Epoch || t < p.Term {
		return false, nil
	}
	raw, err := s.read(ctx, lineageDir(l)+"/"+promiseName(p.Epoch, p.Term))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	_, held, err := matchPromise(raw, l, p.Epoch, p.Term)
	return err == nil && bytes.Equal(held, body), err
}
