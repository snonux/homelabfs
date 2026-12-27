package closurestore

import (
	"context"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// ReadMixedArchives reads the exact artifacts named in a supplied mixed
// checkpoint, independently of CURRENT. Only a store opened without healing
// can supply recovery evidence. This verifies bytes, not the checkpoint's
// history, archive ranges or contents. Recovery must prove those separately.
func (s *Store) ReadMixedArchives(ctx context.Context, cp record.MixedClosureCheckpoint) (map[record.ArtifactRef][]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.err != nil {
		return nil, s.err
	}
	m := cp.Manifest
	if s.heal != nil || s.lock == nil || m.Cluster != s.cluster || m.Closure != s.closure {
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
