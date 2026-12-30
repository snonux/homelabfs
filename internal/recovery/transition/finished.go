package transition

import (
	"context"
	"encoding/binary"
	"errors"
	"io/fs"
	"slices"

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

// Commit is what the log of an attempt has of I4.
type Commit struct {
	Attempt   record.UUID
	Authority record.Hash // of I1
	Revision  uint64      // of the activation
	Value     record.Hash // the SHA-256 of it, as EtcdEvidence has it
}

// Commits are those of every attempt over volume whose I4 is COMPLETE here, whether etcd still has it or not.
func (s *Store) Commits(ctx context.Context, volume record.UUID) (out []Commit, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	attempts, err := s.attempts(ctx)
	if err != nil {
		return nil, err
	}
	for _, id := range attempts {
		recs, err := s.begun(ctx, id)
		if err != nil {
			return nil, err
		}
		if len(recs) == 0 || !slices.Contains(recs[0].Header.Members, volume) {
			continue
		}
		c := Commit{Attempt: id}
		for _, r := range recs {
			for _, e := range r.Evidence {
				switch n := len(e.Locator) - 8; {
				case r.Type != TypeComplete:
				case r.Step == codeI1 && e.Class == ClassAuthority:
					c.Authority = e.Digest
				case r.Step == codeI4 && e.Class == ClassEtcd && n > 0:
					c.Revision, c.Value = binary.BigEndian.Uint64(e.Locator[n:]), e.Digest
				}
			}
		}
		if c.Revision != 0 {
			out = append(out, c)
		}
	}
	return out, nil
}

// LastHold is the reason of the hold that the log of attempt ends with, empty if it ends otherwise.
func (s *Store) LastHold(ctx context.Context, attempt record.UUID) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	recs, err := s.begun(ctx, attempt)
	if err != nil || len(recs) == 0 || recs[len(recs)-1].Type != TypeHold {
		return "", err
	}
	return recs[len(recs)-1].Reason, nil
}

// Reached says how far a step came in the log of attempt: its INTENT, and a COMPLETE of it.
func (s *Store) Reached(ctx context.Context, attempt record.UUID, code uint16) (began, done bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	recs, err := s.begun(ctx, attempt)
	if errors.Is(err, fs.ErrNotExist) {
		return false, false, nil
	}
	for _, r := range recs {
		began = began || r.Type == TypeIntent && r.Step == code
		done = done || r.Type == TypeComplete && r.Step == code
	}
	return began, done, err
}
