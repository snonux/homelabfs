package keepstore

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// PartsCheck is which files of a store of starts were read and are sound. A look with little time goes on where the last one stopped. What
// was read counts as long as the name leads to the same file, as far as its metadata tell. Damage that they do not show is found only by
// a check that begins anew. The zero value is the start.
type PartsCheck struct{ sound map[string]vfs.Info }

// Verify reads all files of the start digest as far as ctx lets it, and holds each against its name, as LoadDigest does. ok is false if it
// is not kept. Starts have files in common, and those are read once. What the files say was looked at when they came or at the opening.
func (s *Starts) Verify(ctx context.Context, digest record.Hash, c *PartsCheck) (ok bool, err error) {
	s.mu.Lock()
	i := s.at(digest)
	if s.err != nil || i < 0 {
		defer s.mu.Unlock()
		return false, s.err
	}
	note, parts := s.names[i], slices.Sorted(maps.Keys(s.kept[i].parts))
	s.mu.Unlock()
	if c.sound == nil {
		c.sound = map[string]vfs.Info{}
	}
	for n, name := range append([]string{note}, parts...) {
		if err := ctx.Err(); err != nil {
			return true, err
		}
		if there, err := s.verifies(ctx, digest, name, n == 0, c); err != nil || !there {
			return there, err
		}
	}
	return true, nil
}

// verifies takes one file. The lock is free between two of them, so ok is false if the start was dropped meanwhile.
func (s *Starts) verifies(ctx context.Context, digest record.Hash, name string, note bool, c *PartsCheck) (ok bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil || s.at(digest) < 0 {
		return false, s.err
	}
	dir := s.parts.dir
	if note {
		dir = s.dir
	}
	info, err := s.infoOf(ctx, path.Join(dir, name))
	if errors.Is(err, fs.ErrNotExist) {
		err = fmt.Errorf("%w: %s is gone", ErrCorrupt, name)
	}
	if err == nil && c.sound[name] == info {
		return true, nil
	}
	delete(c.sound, name)
	if err == nil && note {
		_, err = s.one(ctx, name, s.limits.Bytes)
	} else if err == nil {
		_, err = s.part(ctx, name)
	}
	if err != nil {
		return true, fmt.Errorf("keepstore: start %x: %w", digest[:4], err)
	}
	c.sound[name] = info
	return true, nil
}

func (s *Starts) infoOf(ctx context.Context, name string) (info vfs.Info, err error) {
	f, err := s.b.Open(ctx, name, os.O_RDONLY, 0)
	if err != nil {
		return info, err
	}
	if st, ok := f.(vfs.Statter); ok {
		info, err = st.Stat(ctx)
	} else {
		err = errors.New("the backend has no descriptor metadata")
	}
	if closed := f.Close(); err == nil {
		err = closed
	}
	return info, err
}

// From are the starts of authority that are kept, from the last agreed one on, or all if none of them is agreed. That one is the first
// then, and agreed is true.
func (s *Starts) From(authority record.Hash) (out []KeptStart, agreed bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return nil, false, s.err
	}
	for i := max(s.last, 0); i < len(s.kept); i++ {
		if k := s.kept[i].named(); k.Authority == authority {
			agreed = agreed || i == s.last
			out = append(out, k)
		}
	}
	return out, agreed, nil
}
