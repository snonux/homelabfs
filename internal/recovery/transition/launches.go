package transition

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Launches are those that controlled an attempt of this node to end the authority predecessor over
// volume, and the pair that each began with, in no order. Each of them can have had rights under that authority itself (Takeover, part 18,
// rule 11 of 9b). An attempt that the log of the volume names, and whose own log is gone, counts too: a
// person may have moved it away. One that is damaged is a DamagedLog.
func (s *Store) Launches(ctx context.Context, volume record.UUID, predecessor record.Hash) (out []record.Launch, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	add := func(l record.Launch) {
		if !slices.Contains(out, l) {
			out = append(out, l)
		}
	}
	attempts, err := s.attempts(ctx)
	if err != nil {
		return nil, err
	}
	known := map[record.UUID]bool{}
	for _, id := range attempts {
		recs, err := s.begun(ctx, id)
		if err != nil {
			return nil, err
		}
		known[id] = len(recs) > 0
		if len(recs) == 0 || !slices.Contains(recs[0].Header.Predecessors, predecessor) {
			continue
		}
		for _, r := range recs {
			add(r.Controller)
		}
		for _, e := range recs[0].Evidence {
			l, ok := launchOf(e.Locator)
			if !ok || e.Class != ClassAcknowledge {
				return nil, damaged(s.attemptDir(id), fmt.Errorf("%w: a launch of the pair", ErrCorrupt))
			}
			add(l)
		}
	}
	claims, err := s.read(ctx, s.volumeDir(volume), false)
	for _, r := range claims {
		if r.Type == TypeIntent && !known[r.Attempt] {
			add(r.Controller)
		}
	}
	return out, err
}

// launchEvidence names each launch once: class 6 of the evidence table, with the digest of the launch itself, as it
// has acknowledged nothing yet. A build before reads it as it reads any evidence.
func launchEvidence(launches []record.Launch) (out []Evidence) {
	for _, l := range launches {
		raw := launchBytes(l)
		out = append(out, Evidence{Class: ClassAcknowledge, Digest: sha256.Sum256(raw), Locator: raw})
	}
	return slices.CompactFunc(SortEvidence(out), func(a, b Evidence) bool { return compareEvidence(a, b) == 0 })
}

// begun is an attempts log, empty if the process that made its directory ended before the first record.
func (s *Store) begun(ctx context.Context, attempt record.UUID) ([]Record, error) {
	dir := s.attemptDir(attempt)
	n, err := s.scan(ctx, dir)
	if err != nil || n == 0 {
		return nil, damaged(dir, err)
	}
	return s.read(ctx, dir, true)
}

// attempts lists the logs of attempts by their names.
func (s *Store) attempts(ctx context.Context) (out []record.UUID, err error) {
	dir := s.root() + "/attempts"
	d, err := s.backend.OpenDir(ctx, dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, d.Close()) }()
	for {
		page, err := d.ReadDir(ctx, vfs.MaxReadDir)
		for _, e := range page {
			id, bad := fsapi.ParseUUID(e.Name)
			if bad != nil || !id.Valid() || id.String() != e.Name || !e.Info.Mode.IsDir() {
				return nil, damaged(dir+"/"+e.Name, fmt.Errorf("%w: unexpected entry", ErrCorrupt))
			}
			out = append(out, id)
		}
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
	}
}
