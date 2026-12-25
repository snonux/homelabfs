package participant

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"strconv"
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
	// ErrBlocked: a file of the attempt cannot be read, so the node does not
	// know what it answered, and answers this attempt no more. Every other
	// attempt goes on. The cause is ErrNewer, ErrCorrupt or an error of the disk.
	ErrBlocked = errors.New("participant: attempt blocked by an answer that cannot be read")
	// ErrFull: the store holds as many answers as it may. A person decides.
	ErrFull = errors.New("participant: answer store full")

	// errNotStored: an answer left nothing on the disk, and may be tried again.
	errNotStored = errors.New("participant: answer not stored")
	errClosed    = errors.New("participant: answer store closed")
)

// Root is the node's private control root.
type Root interface {
	vfs.FS
	vfs.Discovery
	vfs.Locker
}

// stored is a copy of one answer; whoever has it may change it.
type stored struct {
	raw    []byte
	answer Answer
}

// Store keeps one node's answers. An entry is written once and never changed
// or removed. From OpenStore to Close it holds the lock of its directory, so it
// is the only writer.
type Store struct {
	mu      sync.Mutex // of the steps, held over the syncs of an answer
	root    Root
	cluster record.UUID
	node    record.UUID
	lock    io.Closer // nil once closed
	answers map[transition.Key][]byte
	blocked map[record.UUID]error // attempts with an unreadable file
	damaged int                   // such files
	failed  error

	// What a person is shown and an install asks. It changes under mu and shown together, and so do lock
	// and failed. shown is held over no call to the disk, so whoever has one of the two may read it (C64).
	shown  sync.Mutex
	gates  Gates // what answers and blocked say
	traces map[record.UUID]*trace
}

// OpenStore reads every answer. While another Store of the directory is open it
// fails with vfs.ErrLocked. The directory of another version beside its own
// refuses the store with ErrNewer. A name that it does not know refuses the whole
// store; a file with the name of an answer that cannot be read as that answer
// blocks its attempt (Blocked). Both stay as they are.
//
// Before it trusts a name or a byte it syncs the control root, each directory
// and each file: an earlier process may have ended before that sync, and a
// person may have put a copy back without one. The answer would be given
// now, lost with the next power cut, and then made again with other bytes.
func OpenStore(ctx context.Context, root Root, cluster, node record.UUID) (_ *Store, err error) {
	if root == nil || !cluster.Valid() || !node.Valid() {
		return nil, fmt.Errorf("%w: store configuration", ErrInvalid)
	}
	if err := root.Mkdir(ctx, Directory, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	s := newStore(root, cluster, node)
	if s.lock, err = root.LockDir(ctx, Directory); err != nil {
		return nil, err
	}
	if err := errors.Join(s.newerElsewhere(ctx), s.load(ctx)); err != nil {
		return nil, errors.Join(err, s.Close())
	}
	return s, nil
}

func newStore(root Root, cluster, node record.UUID) *Store {
	return &Store{root: root, cluster: cluster, node: node, answers: map[transition.Key][]byte{}, blocked: map[record.UUID]error{}, traces: map[record.UUID]*trace{}}
}

// directoryStem and a number name the directory of every version of the store.
const directoryStem = "participant-v"

// newerElsewhere refuses a control root in which another version has answered
// in a directory of its own: the keys that it answered are not known here.
func (s *Store) newerElsewhere(ctx context.Context) error {
	names, err := s.names(ctx)
	if err != nil {
		return err
	}
	for _, name := range names {
		version, ok := strings.CutPrefix(name, directoryStem)
		if _, err := strconv.ParseUint(version, 10, 64); ok && err == nil && name != Directory {
			return fmt.Errorf("%w: directory %s", ErrNewer, name)
		}
	}
	return nil
}

// namer lists names only. The control root of a daemon that runs has its admin socket in it,
// and a listing with what each name is refuses a socket (vfs.Discovery).
type namer interface {
	Names(ctx context.Context, dir string) ([]string, error)
}

func (s *Store) names(ctx context.Context) ([]string, error) {
	if r, ok := s.root.(namer); ok {
		return r.Names(ctx, ".")
	}
	entries, err := s.list(ctx, ".")
	var names []string
	for _, e := range entries {
		names = append(names, e.Name)
	}
	return names, err
}

func (s *Store) load(ctx context.Context) error {
	clusters, err := s.dirs(ctx, Directory)
	if err != nil {
		return err
	}
	for _, c := range clusters {
		if c != s.cluster {
			return corrupt("answers of cluster " + c.String())
		}
		attempts, err := s.dirs(ctx, s.dir())
		if err != nil {
			return err
		}
		for _, a := range attempts {
			if err := s.loadAttempt(ctx, a); err != nil {
				return err
			}
		}
	}
	return nil
}

// Close gives the directory back. The Store then answers nothing more.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lock == nil {
		return nil
	}
	lock := s.lock
	s.shown.Lock()
	s.lock = nil
	s.shown.Unlock()
	return lock.Close()
}

// Blocked returns the attempts that this node answers no more, with the cause.
// Whoever opens the store reports them.
func (s *Store) Blocked() map[record.UUID]error { return maps.Clone(s.blocked) }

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
		if _, err := fmt.Sscanf(name, "s%05d", &step); err != nil || name != fileName(step) || unfinished && !e.Info.Mode.IsRegular() {
			return corrupt("unexpected entry " + dir + "/" + e.Name)
		}
		if unfinished {
			continue // never renamed, so never given
		}
		k := transition.Key{Attempt: attempt, Code: step, Instance: s.node}
		raw, damage, err := s.read(ctx, dir+"/"+name, e.Info)
		if err != nil {
			return err
		}
		if damage == nil {
			damage = s.verify(k, raw)
		}
		if damage != nil {
			s.damaged++
			damage = fmt.Errorf("%s/%s: %w", dir, name, damage)
			s.blocked[attempt] = errors.Join(s.blocked[attempt], damage)
			s.gates.unread = errors.Join(s.gates.unread, fmt.Errorf("%w: %w", ErrBlocked, damage))
			continue
		}
		s.answers[k] = raw
		s.added(decoded(raw))
	}
	return nil
}

// verify tells why raw is not the answer under k.
func (s *Store) verify(k transition.Key, raw []byte) error {
	if _, err := unseal(answerMagic, raw); err == nil && !isStep(k.Code) {
		return fmt.Errorf("%w: step %d", ErrNewer, k.Code)
	}
	a, err := DecodeAnswer(raw)
	if err != nil {
		return err
	}
	if a.Cluster != s.cluster || a.Key != k {
		return corrupt("foreign answer")
	}
	return nil
}

// read syncs a file and returns its bytes. damage says that this file cannot be
// read; err, that nothing can be said about the disk or the caller gave up.
func (s *Store) read(ctx context.Context, name string, info vfs.Info) (b []byte, damage, err error) {
	if !info.Mode.IsRegular() || info.Size <= 0 || info.Size > maxRecordBytes {
		return nil, corrupt("type or size"), nil
	}
	f, err := s.root.Open(ctx, name, os.O_RDONLY, 0)
	if err != nil {
		return nil, err, ctx.Err()
	}
	defer func() { _ = f.Close() }()
	if err := f.Sync(ctx); err != nil {
		return nil, nil, fmt.Errorf("sync %s: %w", name, err)
	}
	b = make([]byte, info.Size)
	if n, err := f.ReadAt(ctx, b, 0); n != len(b) {
		return nil, errors.Join(corrupt("short read"), err), ctx.Err()
	}
	return b, nil, nil
}

func (s *Store) get(k transition.Key) (stored, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, ok := s.answers[k]
	if !ok {
		return stored{}, false
	}
	return stored{bytes.Clone(raw), decoded(raw)}, true
}

// decoded decodes bytes that were verified when they came into the store.
func decoded(raw []byte) Answer {
	a, err := DecodeAnswer(raw)
	if err != nil {
		panic("participant: a stored answer changed in RAM: " + err.Error())
	}
	return a
}

// all calls f with every answer.
func (s *Store) all(f func(Answer)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, raw := range s.answers {
		f(decoded(raw))
	}
}

// open tells why nothing can be said about an attempt.
func (s *Store) open(attempt record.UUID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.openLocked(attempt)
}

func (s *Store) openLocked(attempt record.UUID) error {
	if s.lock == nil {
		return errClosed
	}
	if err := s.blocked[attempt]; err != nil {
		return fmt.Errorf("%w: %w", ErrBlocked, err)
	}
	return nil
}

// writable tells why no answer can be added.
func (s *Store) writable() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.writableLocked()
}

func (s *Store) writableLocked() error {
	if s.failed != nil {
		return fmt.Errorf("%w: %w", ErrFailed, s.failed)
	}
	if len(s.answers)+s.damaged >= maxAnswers {
		return ErrFull
	}
	return nil
}

// put makes a durable and returns its bytes. A key that has an answer keeps it:
// the same request gets the stored bytes, whatever a says, another one is
// refused, and the Store goes on in both cases. An error before the rename left
// nothing: the same request may be tried again, with room on the disk. From
// the rename on the file may or may not be there after a crash, so the Store
// fails; the next OpenStore finds out. The end of ctx does not stop a write.
func (s *Store) put(ctx context.Context, a Answer) ([]byte, error) {
	ctx = context.WithoutCancel(ctx)
	raw, err := EncodeAnswer(a)
	if err != nil { // this node's own fault, so not ErrInvalid, which blames the request
		return nil, fmt.Errorf("participant: this node made no valid answer: %v", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if a.Cluster != s.cluster || a.Key.Instance != s.node {
		return nil, fmt.Errorf("%w: answer of another node", ErrInvalid)
	}
	if err := s.openLocked(a.Key.Attempt); err != nil {
		return nil, err
	}
	if old, ok := s.answers[a.Key]; ok {
		if decoded(old).Request != a.Request {
			return nil, ErrOtherRequest
		}
		return bytes.Clone(old), nil
	}
	if err := s.writableLocked(); err != nil {
		return nil, err
	}
	if err := s.ensureDirs(ctx, a.Key.Attempt.String()); err != nil {
		return nil, fmt.Errorf("%w: %w", errNotStored, err)
	}
	name := s.dir() + "/" + a.Key.Attempt.String() + "/" + fileName(a.Key.Code)
	if _, err := s.root.Stat(ctx, name); !errors.Is(err, fs.ErrNotExist) {
		s.fails(errors.Join(fmt.Errorf("%s exists", name), err))
		return nil, fmt.Errorf("%w: %w", ErrFailed, s.failed)
	}
	spooled := false
	err = vfs.PublishFile(ctx, s.root, name+tmpSuffix, name, raw, func(string) error { // first called when the temporary file is synced
		spooled = true
		return nil
	})
	if err != nil && spooled {
		s.fails(err)
		return nil, fmt.Errorf("%w: %w", ErrFailed, err)
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errNotStored, err)
	}
	s.answers[a.Key] = raw
	s.added(a)
	return bytes.Clone(raw), nil
}

// fails: from now on nobody in this launch knows what is on the disk. The caller holds s.mu.
func (s *Store) fails(why error) {
	s.shown.Lock()
	defer s.shown.Unlock()
	s.failed = why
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
