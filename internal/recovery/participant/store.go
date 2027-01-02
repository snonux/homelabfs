package participant

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"strings"
	"sync"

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
	tree
	mu      sync.Mutex // of the steps, held over the syncs of an answer
	cluster record.UUID
	node    record.UUID
	lock    io.Closer // nil once closed
	answers map[transition.Key][]byte
	blocked map[record.UUID]error // attempts with an unreadable file
	damaged int                   // such files; only OpenStore counts them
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
	if err := errors.Join(s.newerElsewhere(ctx, directoryStem, Directory), s.load(ctx)); err != nil {
		return nil, errors.Join(err, s.Close())
	}
	return s, nil
}

func newStore(root Root, cluster, node record.UUID) *Store {
	return &Store{tree: tree{root}, cluster: cluster, node: node, answers: map[transition.Key][]byte{}, blocked: map[record.UUID]error{}, traces: map[record.UUID]*trace{}}
}

// directoryStem and a number name the directory of every version of the store.
const directoryStem = "participant-v"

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
		raw, damage, err := s.read(ctx, dir+"/"+name, e.Info, maxRecordBytes)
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

func (s *Store) get(k transition.Key) (stored, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, ok := s.answers[k]
	if !ok {
		return stored{}, false
	}
	return stored{bytes.Clone(raw), decoded(raw)}, true
}

// Staying is the trigger of attempt, which stopped the rights of node under predecessor, if the sequencer stays in it
// (transition.Trigger.Stays), else zero. The answer names its request by a digest, so the request is made again and compared. No answer is no
// such attempt.
func (s *Store) Staying(attempt, node record.UUID, predecessor record.Hash) (transition.Trigger, error) {
	if err := s.open(attempt); err != nil {
		return 0, err
	}
	k := transition.Key{Attempt: attempt, Code: StepGate, Instance: node}
	x, ok := s.get(k)
	if !ok {
		return 0, nil
	}
	for _, t := range []transition.Trigger{transition.TriggerReplace, transition.TriggerThird} {
		r := Request{Cluster: s.cluster, Key: k, To: x.answer.Launch, Trigger: t, Closes: []Close{{Predecessor: predecessor}}}
		if x.answer.Request == r.digest() {
			return t, nil
		}
	}
	return 0, nil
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
	if err := s.ensureDirs(ctx, Directory, s.dir(), s.dir()+"/"+a.Key.Attempt.String()); err != nil {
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
