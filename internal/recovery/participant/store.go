package participant

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"sync"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Directory is the store's directory in a node's control root:
//
//	participant-v1/<cluster>/<attempt>/s<step5>.hfsntpa
const Directory = "participant-v1"

const (
	suffix    = ".hfsntpa"
	tmpSuffix = ".tmp"
)

// maxAnswers bounds the files of one store; a test lowers it.
var maxAnswers = 4096

var (
	// ErrFailed: a write ended without a known result. This Store gives what
	// it already had and takes nothing more until it is opened again.
	ErrFailed = errors.New("participant: answer store failed")
	// ErrFull: the store holds as many answers as it may. A person decides.
	ErrFull = errors.New("participant: answer store full")
)

// Root is the node's private control root.
type Root interface {
	vfs.FS
	vfs.Discovery
}

type stored struct {
	raw    []byte
	answer Answer
}

// Store keeps one node's answers. An entry is written once and never changed
// or removed. The Store is the only writer of its directory.
type Store struct {
	mu      sync.Mutex
	root    Root
	cluster record.UUID
	node    record.UUID
	answers map[transition.Key]stored
	failed  error
}

// OpenStore reads every answer. Anything it does not know in its directory,
// a torn or a foreign file included, refuses the whole store and stays as it
// is: a node that cannot read what it answered must answer nothing.
//
// It syncs each directory that it reads before it trusts the names in it. An earlier process
// may have ended between the rename and that sync; its answer would be given
// now, lost with the next power cut, and then made again with other bytes.
func OpenStore(ctx context.Context, root Root, cluster, node record.UUID) (*Store, error) {
	if root == nil || !cluster.Valid() || !node.Valid() {
		return nil, fmt.Errorf("%w: store configuration", ErrInvalid)
	}
	s := &Store{root: root, cluster: cluster, node: node, answers: map[transition.Key]stored{}}
	clusters, err := s.dirs(ctx, Directory)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	for _, c := range clusters {
		if c != cluster {
			return nil, corrupt("answers of cluster " + c.String())
		}
		attempts, err := s.dirs(ctx, s.dir())
		if err != nil {
			return nil, err
		}
		for _, a := range attempts {
			if err := s.loadAttempt(ctx, a); err != nil {
				return nil, err
			}
		}
	}
	return s, nil
}

func (s *Store) dir() string { return Directory + "/" + s.cluster.String() }

func fileName(step uint16) string { return fmt.Sprintf("s%05d%s", step, suffix) }

// dirs lists a level whose every entry must be a directory named by a UUID.
func (s *Store) dirs(ctx context.Context, dir string) ([]record.UUID, error) {
	entries, err := s.list(ctx, dir)
	if err != nil {
		return nil, err
	}
	var out []record.UUID
	for _, e := range entries {
		u, err := fsapi.ParseUUID(e.Name)
		if err != nil || !u.Valid() || u.String() != e.Name || !e.Info.Mode.IsDir() {
			return nil, corrupt("unexpected entry " + dir + "/" + e.Name)
		}
		out = append(out, u)
	}
	return out, nil
}

// list syncs a directory and returns its entries.
func (s *Store) list(ctx context.Context, dir string) ([]vfs.Entry, error) {
	d, err := s.root.OpenDir(ctx, dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = d.Close() }()
	if err := s.root.SyncDir(ctx, dir); err != nil {
		return nil, err
	}
	var out []vfs.Entry
	for {
		page, err := d.ReadDir(ctx, vfs.MaxReadDir)
		out = append(out, page...)
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

func (s *Store) loadAttempt(ctx context.Context, attempt record.UUID) error {
	dir := s.dir() + "/" + attempt.String()
	entries, err := s.list(ctx, dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		name, unfinished := strings.CutSuffix(e.Name, tmpSuffix)
		var step uint16
		if _, err := fmt.Sscanf(name, "s%05d", &step); err != nil || name != fileName(step) || !e.Info.Mode.IsRegular() {
			return corrupt("unexpected entry " + dir + "/" + e.Name)
		}
		if unfinished {
			continue // never renamed, so never given
		}
		raw, err := s.read(ctx, dir+"/"+name, e.Info.Size)
		if err != nil {
			return err
		}
		a, err := DecodeAnswer(raw)
		if err != nil {
			return fmt.Errorf("%s/%s: %w", dir, name, err)
		}
		if k := (transition.Key{Attempt: attempt, Code: step, Instance: s.node}); a.Cluster != s.cluster || a.Key != k {
			return corrupt("foreign answer in " + dir + "/" + name)
		}
		s.answers[a.Key] = stored{raw, a}
	}
	return nil
}

func (s *Store) read(ctx context.Context, name string, size int64) ([]byte, error) {
	if size <= 0 || size > maxRecordBytes {
		return nil, corrupt("size of " + name)
	}
	f, err := s.root.Open(ctx, name, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	b := make([]byte, size)
	if n, err := f.ReadAt(ctx, b, 0); n != len(b) {
		return nil, errors.Join(corrupt("short read of "+name), err)
	}
	return b, nil
}

func (s *Store) get(k transition.Key) (stored, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.answers[k]
	return a, ok
}

// all calls f for every stored answer.
func (s *Store) all(f func(Answer)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range s.answers {
		f(a.answer)
	}
}

// writable refuses before a step has an effect whose answer cannot be kept.
func (s *Store) writable() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.writableLocked()
}

func (s *Store) writableLocked() error {
	if s.failed != nil {
		return fmt.Errorf("%w: %w", ErrFailed, s.failed)
	}
	if len(s.answers) >= maxAnswers {
		return ErrFull
	}
	return nil
}

// put makes a durable and returns its bytes. An error before the rename left
// nothing: the same request may be tried again, with room on the disk. From
// the rename on the file may or may not be there after a crash, so the Store
// fails; the next OpenStore finds out. The end of ctx does not stop a write.
func (s *Store) put(ctx context.Context, a Answer) ([]byte, error) {
	ctx = context.WithoutCancel(ctx)
	raw, err := EncodeAnswer(a)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.writableLocked(); err != nil {
		return nil, err
	}
	if a.Cluster != s.cluster || a.Key.Instance != s.node {
		return nil, fmt.Errorf("%w: answer of another node", ErrInvalid)
	}
	if err := s.ensureDirs(ctx, a.Key.Attempt.String()); err != nil {
		return nil, fmt.Errorf("answer not stored: %w", err)
	}
	name := s.dir() + "/" + a.Key.Attempt.String() + "/" + fileName(a.Key.Code)
	if _, err := s.root.Stat(ctx, name); !errors.Is(err, fs.ErrNotExist) {
		s.failed = errors.Join(fmt.Errorf("%s exists", name), err)
		return nil, fmt.Errorf("%w: %w", ErrFailed, s.failed)
	}
	spooled := false
	err = vfs.PublishFile(ctx, s.root, name+tmpSuffix, name, raw, func(string) error { // first called when the temporary file is synced
		spooled = true
		return nil
	})
	if err != nil && spooled {
		s.failed = err
		return nil, fmt.Errorf("%w: %w", ErrFailed, err)
	}
	if err != nil {
		return nil, fmt.Errorf("answer not stored: %w", err)
	}
	s.answers[a.Key] = stored{raw, a}
	return bytes.Clone(raw), nil
}

// ensureDirs creates each level and syncs its parent, also of a level that
// exists: an earlier process may have ended between the two.
func (s *Store) ensureDirs(ctx context.Context, attempt string) error {
	parent := "."
	for _, dir := range []string{Directory, s.dir(), s.dir() + "/" + attempt} {
		if err := s.root.Mkdir(ctx, dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		if err := s.root.SyncDir(ctx, parent); err != nil {
			return err
		}
		parent = dir
	}
	return nil
}
