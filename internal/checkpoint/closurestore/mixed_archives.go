package closurestore

import (
	"context"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// ReadMixedCheckpoint loads a staged artifact under its exact file
// reference and the caller's independent checkpoint digest D. Neither
// its presence nor D proves publication or authorizes using the image.
// A start comes without its table of operations (record.WithMixedOperations).
func (s *Store) ReadMixedCheckpoint(ctx context.Context, ref record.ArtifactRef, digest record.Hash) (*record.MixedClosureCheckpoint, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.mixedReader(ctx); err != nil {
		return nil, err
	}
	if ref.Length == 0 || ref.Length > record.MaxFrame || digest == (record.Hash{}) {
		return nil, fmt.Errorf("%w: need a bounded mixed checkpoint and digest", ErrRefused)
	}
	raw, err := s.get(ctx, ref)
	if err != nil {
		return nil, err
	}
	cp, err := record.DecodeMixedClosureCheckpoint(raw)
	if err != nil {
		var problem *record.Error
		if errors.As(err, &problem) && problem.Kind == record.Unsupported {
			return nil, fmt.Errorf("%w: need a 3.5 mixed checkpoint: %w", ErrRefused, err)
		}
		return nil, fmt.Errorf("%w: mixed checkpoint: %w", ErrCorrupt, err)
	}
	got, err := record.MixedClosureCheckpointDigest(cp)
	if err != nil || got != digest || cp.Manifest.Cluster != s.cluster || cp.Manifest.Closure != s.closure {
		return nil, fmt.Errorf("%w: mixed checkpoint identity mismatch", ErrCorrupt)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &cp, nil
}

// Require the open store without calling ready, which may settle a repair.
func (s *Store) mixedReader(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.err != nil {
		return s.err
	}
	if s.heal != nil || s.lock == nil {
		return fmt.Errorf("%w: need an open closure store without healing", ErrRefused)
	}
	return nil
}

// ReadMixedArchives reads the exact artifacts named in a supplied mixed
// checkpoint, independently of CURRENT. Only a store opened without healing
// can supply recovery evidence. This verifies bytes, not the checkpoint's
// history, archive ranges or contents. Recovery must prove those separately.
func (s *Store) ReadMixedArchives(ctx context.Context, cp record.MixedClosureCheckpoint) (map[record.ArtifactRef][]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.mixedReader(ctx); err != nil {
		return nil, err
	}
	m := cp.Manifest
	if m.Cluster != s.cluster || m.Closure != s.closure {
		return nil, fmt.Errorf("%w: mixed archives require the original open closure store without healing", ErrRefused)
	}
	if err := mixedArchiveBudget(m.Archive); err != nil {
		return nil, err
	}
	if _, err := record.EncodeMixedClosureCheckpoint(cp); err != nil {
		return nil, fmt.Errorf("%w: invalid mixed checkpoint: %v", ErrRefused, err)
	}
	all := make(map[record.ArtifactRef][]byte, len(m.Archive))
	for _, a := range m.Archive {
		raw, err := s.get(ctx, a.Artifact)
		if err != nil {
			return nil, err
		}
		all[a.Artifact] = raw
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return all, nil
}

// Check the whole list before reading even one file. Count all artifacts,
// including any beyond the requested replay prefixes.
func mixedArchiveBudget(list []record.ArchiveRef) error {
	if len(list) == 0 || len(list) > 4096 {
		return fmt.Errorf("%w: need 1 to 4096 mixed archives", ErrRefused)
	}
	room := uint64(64 << 20)
	seen := make(map[record.Hash]bool, len(list))
	for _, a := range list {
		ref := a.Artifact
		if seen[ref.SHA256] || ref.Length == 0 || ref.Length > room {
			return fmt.Errorf("%w: repeated archive or invalid size in 64 MiB archive set", ErrRefused)
		}
		seen[ref.SHA256] = true
		room -= ref.Length
	}
	return nil
}
