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
	"git.buetow.org/homelabfs/internal/vfs"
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
	maxNumber = 1e8 - 1
)

// files are records of one kind, each a file named by its number and the hash of its bytes, in
// the order in which they came. It is the only user of its directory until Close.
type files struct {
	mu     sync.Mutex
	b      Backend
	dir    string
	limits Limits
	lock   io.Closer
	names  []string // in the order of their numbers
	sizes  []int64  // of names
	bytes  int64
	drops  bool     // this kind of store may remove its first records (drop.go)
	first  int      // the number of the first record that belongs to the store; those before it were removed
	stale  []string // files of removed records that a cut left
	err    error
	// look reads a record at the opening and gives its size, for a kind that is not handed over in one piece.
	look func(ctx context.Context, name string, room int64) (int64, error)
}

// open opens or creates the directory and hands each record to read once, in order. It syncs the
// directory first: a name that it finds may come from a rename that a process which died never
// made durable. While another store of dir is open it fails with vfs.ErrLocked.
func (s *files) open(ctx context.Context, b Backend, dir string, limits Limits, read func([]byte) error) (retErr error) {
	if limits.Records == 0 {
		limits.Records = 4096
	}
	if limits.Bytes == 0 {
		limits.Bytes = 256 << 20
	}
	if limits.Records < 0 || limits.Records > maxNumber || limits.Bytes < 0 {
		return errors.New("keepstore: invalid limits")
	}
	if err := makeDir(ctx, b, dir); err != nil {
		return fmt.Errorf("keepstore: %w", err)
	}
	lock, err := b.LockDir(ctx, dir)
	if err != nil {
		return fmt.Errorf("keepstore: %w", err)
	}
	s.b, s.dir, s.limits, s.lock = b, dir, limits, lock
	defer func() {
		if retErr != nil {
			retErr = errors.Join(retErr, lock.Close())
		}
	}()
	if err := b.SyncDir(ctx, dir); err != nil {
		return fmt.Errorf("keepstore: %w", err)
	}
	if err := s.list(ctx); err != nil {
		return fmt.Errorf("keepstore: %w", err)
	}
	if s.bytes, err = s.each(ctx, read); err != nil {
		return fmt.Errorf("keepstore: %w", err)
	}
	return nil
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
func (s *files) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lock == nil {
		return nil
	}
	lock := s.lock
	s.lock, s.err = nil, errClosed
	return lock.Close()
}

// put makes the records durable in their order, each before the next, and leaves out those that
// are there already. Nothing is written if they do not all have room.
func (s *files) put(ctx context.Context, records [][]byte) error {
	has := map[string]bool{}
	for _, name := range s.names {
		has[digestOf(name)] = true
	}
	type file struct {
		digest string
		raw    []byte
	}
	var fresh []file
	total := s.bytes
	for _, raw := range records {
		sum := sha256.Sum256(raw)
		digest := hex.EncodeToString(sum[:])
		if has[digest] {
			continue
		}
		has[digest] = true
		fresh = append(fresh, file{digest, raw})
		if total += int64(len(raw)); total > s.limits.Bytes || len(s.names)+len(fresh) > s.limits.Records {
			return fmt.Errorf("keepstore: %w: %d records and %d bytes are the limit", ErrFull, s.limits.Records, s.limits.Bytes)
		}
	}
	for _, f := range fresh {
		if err := s.publish(ctx, f.digest, int64(len(f.raw)), func(ctx context.Context, name string) error {
			return vfs.PublishFile(ctx, s.b, path.Join(s.dir, temporary), name, f.raw, nil)
		}); err != nil {
			return err
		}
	}
	return nil
}

// publish makes the next record durable by write, which gets its path. The caller made sure that it has room.
func (s *files) publish(ctx context.Context, digest string, size int64, write func(ctx context.Context, name string) error) error {
	if err := ctx.Err(); err != nil {
		return err // what is written so far is a beginning, and is durable
	}
	number := s.first + len(s.names)
	if number > maxNumber {
		return fmt.Errorf("keepstore: %w: record %d", ErrFull, number)
	}
	name := fmt.Sprintf("%0*d-%s%s", digits, number, digest, suffix)
	// A publication is not cut by ctx: between its steps a sound store would become uncertain.
	if err := write(context.WithoutCancel(ctx), path.Join(s.dir, name)); err != nil {
		s.err = fmt.Errorf("keepstore: %w: %w", ErrUncertain, err)
		return s.err
	}
	s.names, s.sizes, s.bytes = append(s.names, name), append(s.sizes, size), s.bytes+size
	return nil
}

func digestOf(name string) string { return strings.TrimSuffix(name[digits+1:], suffix) }

// list reads the names. A gap in the numbers is a record that is gone, because each was
// durable before the next. The numbers begin at one, or where the store says that it begins (drop).
func (s *files) list(ctx context.Context) (retErr error) {
	d, err := s.b.OpenDir(ctx, s.dir)
	if err != nil {
		return err
	}
	defer func() { retErr = errors.Join(retErr, d.Close()) }()
	for {
		entries, err := d.ReadDir(ctx, 256)
		for _, e := range entries {
			if e.Name == temporary || s.drops && e.Name == beginning || s.look != nil && e.Name == arriving {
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
	coming := false
	if s.first, coming, err = s.begins(ctx); err != nil {
		return err
	}
	before := slices.IndexFunc(s.names, func(name string) bool { n, _ := numberOf(name); return n >= s.first })
	if before < 0 {
		before = len(s.names)
	}
	s.stale, s.names = s.names[:before:before], s.names[before:]
	if coming && len(s.stale) > 0 {
		return fmt.Errorf("%w: %s is before the record that the store is to begin at", ErrCorrupt, s.stale[0])
	}
	if s.first > 1 && len(s.names) == 0 && !coming {
		return fmt.Errorf("%w: record %d, the first one behind those that were removed, is gone", ErrCorrupt, s.first)
	}
	for i, name := range s.names {
		if n, _ := numberOf(name); n != s.first+i {
			return fmt.Errorf("%w: %s is where record %d belongs", ErrCorrupt, name, s.first+i)
		}
	}
	if coming {
		return s.settle(ctx)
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

// each reads and verifies every record, hands it to use, and returns the size of all.
func (s *files) each(ctx context.Context, use func([]byte) error) (total int64, err error) {
	s.sizes = nil
	for _, name := range s.names {
		if s.look != nil {
			size, err := s.look(ctx, name, s.limits.Bytes-total)
			if err != nil {
				return 0, err
			}
			total, s.sizes = total+size, append(s.sizes, size)
			continue
		}
		raw, err := s.one(ctx, name, s.limits.Bytes-total)
		if err != nil {
			return 0, err
		}
		total += int64(len(raw))
		s.sizes = append(s.sizes, int64(len(raw)))
		if err := use(raw); err != nil {
			return 0, fmt.Errorf("%w: %s: %w", ErrCorrupt, name, err)
		}
	}
	if len(s.names) > s.limits.Records {
		return 0, fmt.Errorf("%w: %d records are there, %d are the limit", ErrFull, len(s.names), s.limits.Records)
	}
	return total, nil
}

// one is the record in the file name, with the bytes that the name says.
func (s *files) one(ctx context.Context, name string, room int64) ([]byte, error) {
	raw, err := s.read(ctx, name, room)
	if err != nil {
		return nil, err
	}
	if sum := sha256.Sum256(raw); hex.EncodeToString(sum[:]) != digestOf(name) {
		return nil, fmt.Errorf("%w: %s has other bytes than its name says", ErrCorrupt, name)
	}
	return raw, nil
}

func (s *files) read(ctx context.Context, name string, room int64) (_ []byte, retErr error) {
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
