package transition

import (
	"context"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Finished says whether the log of attempt ends with FINISHED. One that has no log, as its process ended before, is not.
func (s *Store) Finished(ctx context.Context, attempt record.UUID) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	recs, err := s.begun(ctx, attempt)
	return len(recs) > 0 && recs[len(recs)-1].Type == TypeFinished, err
}
