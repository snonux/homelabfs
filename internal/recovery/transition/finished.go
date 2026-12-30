package transition

import (
	"context"
	"errors"
	"io/fs"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Finished says whether the log of attempt ends with FINISHED. One that has no log, as its process ended before or a person moved it away, is not.
func (s *Store) Finished(ctx context.Context, attempt record.UUID) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	recs, err := s.begun(ctx, attempt)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return len(recs) > 0 && recs[len(recs)-1].Type == TypeFinished, err
}
