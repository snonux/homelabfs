package transition

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// read verifies one log directory in full: names exactly r1..rN, private
// single-link files, every record decodes, the hash chain holds and the
// log-level type rules hold. A missing attempts log is fs.ErrNotExist; a
// missing volumes log is empty.
func (s *Store) read(ctx context.Context, dir string, attempts bool) ([]Record, error) {
	recs, _, err := s.readLog(ctx, dir, attempts)
	return recs, err
}

// readLog is read plus the SHA-256 of the exact bytes of the last record.
func (s *Store) readLog(ctx context.Context, dir string, attempts bool) (_ []Record, _ record.Hash, err error) {
	defer func() { err = damaged(dir, err) }()
	if _, err := s.backend.Stat(ctx, dir); errors.Is(err, fs.ErrNotExist) && !attempts {
		return nil, record.Hash{}, nil
	} else if err != nil {
		return nil, record.Hash{}, err
	}
	n, err := s.scan(ctx, dir)
	if err != nil {
		return nil, record.Hash{}, err
	}
	if err := s.settle(ctx, dir, n); err != nil {
		return nil, record.Hash{}, err
	}
	if attempts && n == 0 {
		return nil, record.Hash{}, fmt.Errorf("%w: empty attempts log", ErrCorrupt)
	}
	out := make([]Record, 0, n)
	var prev []byte
	for i := uint64(1); i <= n; i++ {
		raw, err := s.readFile(ctx, dir+"/"+recordName(i))
		if err != nil {
			return nil, record.Hash{}, err
		}
		r, err := Decode(raw)
		if err != nil {
			return nil, record.Hash{}, err
		}
		if err := s.checkLink(r, i, prev, attempts); err != nil {
			return nil, record.Hash{}, err
		}
		out, prev = append(out, r), raw
	}
	var last record.Hash
	if prev != nil {
		last = sha256.Sum256(prev)
	}
	return out, last, nil
}

// DamagedLog is one log that says ErrCorrupt. Nothing else of the store is concerned: a person moves
// exactly Dir out of the control root and keeps it, and then the store goes on without it, also in a
// process that runs.
type DamagedLog struct {
	Dir string // below the control root
	err error
}

func (e *DamagedLog) Error() string {
	return "transition: the log " + e.Dir + " is damaged: " + e.err.Error()
}
func (e *DamagedLog) Unwrap() error { return e.err }

func damaged(dir string, err error) error {
	if !errors.Is(err, ErrCorrupt) {
		return err
	}
	return &DamagedLog{dir, err}
}

// settle makes a log of n records durable before anything relies on it. A
// process that ended between the rename of a record and the sync of its name
// left one that a power cut can still take. That can only be
// the last record: append never goes on after a failed sync, and a later
// process comes through here first. A failed sync refuses the log.
func (s *Store) settle(ctx context.Context, dir string, n uint64) error {
	if s.durable[dir] {
		return nil
	}
	if n > 0 {
		f, err := s.backend.Open(ctx, dir+"/"+recordName(n), os.O_RDONLY, 0)
		if err != nil {
			return err
		}
		if err := errors.Join(f.Sync(ctx), f.Close()); err != nil {
			return fmt.Errorf("transition: log is not durable: %w", err)
		}
	}
	if err := s.backend.SyncDir(ctx, dir); err != nil {
		return fmt.Errorf("transition: log is not durable: %w", err)
	}
	s.durable[dir] = true
	return nil
}

func (s *Store) checkLink(r Record, ordinal uint64, prev []byte, attempts bool) error {
	if r.Cluster != s.cluster || r.Ordinal != ordinal {
		return fmt.Errorf("%w: cluster or ordinal %d", ErrCorrupt, ordinal)
	}
	if prev != nil {
		h := sha256.Sum256(prev)
		if !bytes.Equal(r.Previous[:], h[:]) {
			return fmt.Errorf("%w: hash chain at %d", ErrCorrupt, ordinal)
		}
	}
	switch {
	case attempts && (ordinal == 1) != (r.Type == TypeAttempt):
		return fmt.Errorf("%w: ATTEMPT must be exactly ordinal 1", ErrCorrupt)
	case attempts && r.Type == TypeIntent && r.Step == 0:
		return fmt.Errorf("%w: volume intent in attempts log", ErrCorrupt)
	case !attempts && (r.Type != TypeIntent || r.Step != 0) && r.Type != TypeSuperseded:
		return fmt.Errorf("%w: type %d in volumes log", ErrCorrupt, r.Type)
	}
	return nil
}

// scan counts record files and checks names, metadata and contiguity.
func (s *Store) scan(ctx context.Context, dir string) (n uint64, retErr error) {
	d, err := s.backend.OpenDir(ctx, dir)
	if err != nil {
		return 0, err
	}
	defer func() { retErr = errors.Join(retErr, d.Close()) }()
	var high uint64
	for {
		entries, err := d.ReadDir(ctx, 64)
		for _, e := range entries {
			if name, temp := strings.CutSuffix(e.Name, tempSuffix); temp && e.Info.Mode.IsRegular() {
				if _, ok := parseName(name); ok {
					continue
				}
			}
			ord, ok := parseName(e.Name)
			if !ok || e.Info.Mode != 0o600 || e.Info.Links != 1 || e.Info.Size > MaxRecordBytes {
				return 0, fmt.Errorf("%w: file %q", ErrCorrupt, e.Name)
			}
			n++
			high = max(high, ord)
			if n > uint64(recordCap) {
				return 0, fmt.Errorf("%w: more than %d records", ErrCorrupt, recordCap)
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return 0, err
		}
	}
	if high != n {
		return 0, fmt.Errorf("%w: hole in %s", ErrCorrupt, dir)
	}
	return n, nil
}

func (s *Store) readFile(ctx context.Context, name string) (_ []byte, retErr error) {
	f, err := s.backend.Open(ctx, name, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	st, ok := f.(vfs.Statter)
	if !ok {
		return nil, errors.New("transition: backend lacks descriptor metadata")
	}
	info, err := st.Stat(ctx)
	if err != nil {
		return nil, err
	}
	if info.Mode != 0o600 || info.Links != 1 || info.Size < headerBytes+4 || info.Size > MaxRecordBytes {
		return nil, fmt.Errorf("%w: %s metadata", ErrCorrupt, name)
	}
	b := make([]byte, info.Size)
	if k, err := f.ReadAt(ctx, b, 0); k != len(b) {
		return nil, errors.Join(io.ErrUnexpectedEOF, err)
	}
	return b, nil
}
