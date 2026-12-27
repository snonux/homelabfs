// Package keepstore keeps what a recovery of the closure's transactions rests on and no
// journal has: the copies and places of origintxn.Recovered.Volatile. Keep is the Retain of
// fsservice.TransactionRecovery; what Load returns goes into the Equivalents of each later
// recovery, beside whatever is sealed then.
//
// One file has one record. Its name has its number and the hash of its bytes, and it gets the
// name only once the bytes are durable; the next record begins once the name is. So a power
// cut leaves a beginning of what was to be kept, in its order (W1 in
// docs/spec/Transactions/10-one-order-mixed-chain.md). Nothing is replaced and nothing is
// removed: that belongs to the trim below a checkpoint. No daemon opens a store yet.
package keepstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"

	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/vfs"
)

var (
	// ErrCorrupt marks a directory with a record that is damaged, or missing below one that
	// is still there. Nothing is repaired: it can be the only trace of an answer. The loss of
	// the last records, or of all, cannot be seen here: it looks like a store that never had
	// them, so the same records belong on a second disk too.
	ErrCorrupt = errors.New("the kept recovery evidence is damaged")
	// ErrFull refuses to keep more than the limits; nothing of the call is written.
	ErrFull = errors.New("no room for more recovery evidence")
	// ErrUncertain ends a store after a failed write. A later Open syncs the directory and
	// takes what is there then. That rests on docs/spec/Local-io.md, "Assumed storage
	// contract": a sync that failed is not forgotten by the next one.
	ErrUncertain = errors.New("the kept recovery evidence is uncertain until it is opened again")

	// ErrDiffer refuses stores that hold different places for one authority.
	ErrDiffer = errors.New("two recoveries kept different ends of one authority")

	errClosed = errors.New("the store of recovery evidence is closed")
)

// Limits bound a store; zero takes the default.
type Limits struct {
	Records int   // default 4096
	Bytes   int64 // of all files together, default 256 MiB
}

// Backend is the disk of a store.
type Backend interface {
	segment.Backend
	vfs.Locker
}

const (
	temporary = "unfinished.tmp"
	suffix    = ".kept"
	digits    = 8
)

// Store is the only user of its directory until Close.
type Store struct {
	mu     sync.Mutex
	b      Backend
	dir    string
	limits Limits
	lock   io.Closer
	names  []string // in the order of their numbers
	bytes  int64
	err    error
}

// Open opens or creates the store in dir and reads all of it once. It syncs the directory
// first: a name that it finds may come from a rename that a process which died never made
// durable. While another store of dir is open it fails with vfs.ErrLocked.
func Open(ctx context.Context, b Backend, dir string, limits Limits) (_ *Store, retErr error) {
	if limits.Records == 0 {
		limits.Records = 4096
	}
	if limits.Bytes == 0 {
		limits.Bytes = 256 << 20
	}
	if limits.Records < 0 || limits.Records > 1e8-1 || limits.Bytes < 0 {
		return nil, errors.New("keepstore: invalid limits")
	}
	if err := makeDir(ctx, b, dir); err != nil {
		return nil, fmt.Errorf("keepstore: %w", err)
	}
	lock, err := b.LockDir(ctx, dir)
	if err != nil {
		return nil, fmt.Errorf("keepstore: %w", err)
	}
	s := &Store{b: b, dir: dir, limits: limits, lock: lock}
	defer func() {
		if retErr != nil {
			retErr = errors.Join(retErr, lock.Close())
		}
	}()
	if err := b.SyncDir(ctx, dir); err != nil {
		return nil, fmt.Errorf("keepstore: %w", err)
	}
	if err := s.list(ctx); err != nil {
		return nil, fmt.Errorf("keepstore: %w", err)
	}
	if _, err := s.load(ctx, true); err != nil {
		return nil, fmt.Errorf("keepstore: %w", err)
	}
	return s, nil
}

func makeDir(ctx context.Context, b Backend, dir string) error {
	if dir == "." || path.Clean(dir) != dir || path.IsAbs(dir) || strings.HasPrefix(dir, "..") {
		return fmt.Errorf("no directory of its own: %q", dir)
	}
	at := ""
	for part := range strings.SplitSeq(dir, "/") {
		at = path.Join(at, part)
		if err := b.Mkdir(ctx, at, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		if err := b.SyncDir(ctx, path.Dir(at)); err != nil {
			return err
		}
	}
	return nil
}

// Close gives the directory back. Every other call fails from then on.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lock == nil {
		return nil
	}
	lock := s.lock
	s.lock, s.err = nil, errClosed
	return lock.Close()
}

// Load returns everything that is kept, in the order in which it was kept.
func (s *Store) Load(ctx context.Context) ([]origintxn.Equivalent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return nil, s.err
	}
	return s.load(ctx, false)
}

// Keep makes the records durable in their order, each before the next. One that the store
// has already is not written again, so Keep can be called again after a power cut. It
// returns nil only once all of them are durable.
func (s *Store) Keep(ctx context.Context, records []origintxn.Equivalent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	has := map[string]bool{}
	for _, name := range s.names {
		has[digestOf(name)] = true
	}
	type file struct {
		digest string
		raw    []byte
	}
	var files []file
	total := s.bytes
	for i, e := range records {
		raw, err := encode(e)
		if err != nil {
			return fmt.Errorf("keepstore: record %d: %w", i, err)
		}
		sum := sha256.Sum256(raw)
		digest := hex.EncodeToString(sum[:])
		if has[digest] {
			continue
		}
		has[digest] = true
		files = append(files, file{digest, raw})
		if total += int64(len(raw)); total > s.limits.Bytes || len(s.names)+len(files) > s.limits.Records {
			return fmt.Errorf("keepstore: %w: %d records and %d bytes are the limit", ErrFull, s.limits.Records, s.limits.Bytes)
		}
	}
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return err // what is written so far is a beginning, and is durable
		}
		name := fmt.Sprintf("%0*d-%s%s", digits, len(s.names)+1, f.digest, suffix)
		// A publication is not cut by ctx: between its steps a sound store would become uncertain.
		if err := vfs.PublishFile(context.WithoutCancel(ctx), s.b, path.Join(s.dir, temporary), path.Join(s.dir, name), f.raw, nil); err != nil {
			s.err = fmt.Errorf("keepstore: %w: %w", ErrUncertain, err)
			return s.err
		}
		s.names, s.bytes = append(s.names, name), s.bytes+int64(len(f.raw))
	}
	return nil
}

func digestOf(name string) string { return strings.TrimSuffix(name[digits+1:], suffix) }

// list reads the names. A gap in the numbers is a record that is gone, because each was
// durable before the next.
func (s *Store) list(ctx context.Context) (retErr error) {
	d, err := s.b.OpenDir(ctx, s.dir)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, d.Close()) }()
	for {
		entries, err := d.ReadDir(ctx, 256)
		for _, e := range entries {
			if e.Name == temporary {
				continue // of a write that was cut: never read, and the next write replaces it
			}
			if _, ok := numberOf(e.Name); !ok {
				return fmt.Errorf("%w: a file that is not its own: %q", ErrCorrupt, e.Name)
			}
			s.names = append(s.names, e.Name)
		}
		if errors.Is(err, io.EOF) || err == nil && len(entries) == 0 {
			break
		}
		if err != nil {
			return err
		}
	}
	slices.Sort(s.names)
	for i, name := range s.names {
		if n, _ := numberOf(name); n != i+1 {
			return fmt.Errorf("%w: %s is where record %d belongs", ErrCorrupt, name, i+1)
		}
	}
	return nil
}

func numberOf(name string) (int, bool) {
	number, rest, ok := strings.Cut(name, "-")
	n, err := strconv.Atoi(number)
	digest, kept := strings.CutSuffix(rest, suffix)
	raw, hexErr := hex.DecodeString(digest)
	return n, ok && kept && err == nil && hexErr == nil && n > 0 && len(raw) == sha256.Size && name == fmt.Sprintf("%0*d-%x%s", digits, n, raw, suffix)
}

// load reads and verifies every record. count adds up their sizes.
func (s *Store) load(ctx context.Context, count bool) ([]origintxn.Equivalent, error) {
	var out []origintxn.Equivalent
	var total int64
	for _, name := range s.names {
		raw, err := s.read(ctx, name, s.limits.Bytes-total)
		if err != nil {
			return nil, err
		}
		total += int64(len(raw))
		if sum := sha256.Sum256(raw); hex.EncodeToString(sum[:]) != digestOf(name) {
			return nil, fmt.Errorf("%w: %s has other bytes than its name says", ErrCorrupt, name)
		}
		e, err := decode(raw)
		if err != nil {
			return nil, fmt.Errorf("%w: %s: %w", ErrCorrupt, name, err)
		}
		out = append(out, e)
	}
	if len(out) > s.limits.Records {
		return nil, fmt.Errorf("%w: %d records are there, %d are the limit", ErrFull, len(out), s.limits.Records)
	}
	if count {
		s.bytes = total
	}
	return out, nil
}

func (s *Store) read(ctx context.Context, name string, room int64) (_ []byte, retErr error) {
	f, err := s.b.Open(ctx, path.Join(s.dir, name), os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	st, ok := f.(vfs.Statter)
	if !ok {
		return nil, errors.New("the backend has no descriptor metadata")
	}
	info, err := st.Stat(ctx)
	if err != nil {
		return nil, err
	}
	if info.Size > room {
		return nil, fmt.Errorf("%w: %s does not fit into %d bytes", ErrFull, name, s.limits.Bytes)
	}
	raw := make([]byte, info.Size)
	if n, err := f.ReadAt(ctx, raw, 0); n != len(raw) {
		return nil, fmt.Errorf("read %s: %w", name, errors.Join(io.ErrUnexpectedEOF, err))
	}
	return raw, nil
}
