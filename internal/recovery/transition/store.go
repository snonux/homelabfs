package transition

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strconv"
	"strings"
	"sync"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Backend is the controller node's private control root.
type Backend interface {
	vfs.FS
	vfs.Locker
	Stat(context.Context, string) (vfs.Info, error)
	OpenDir(context.Context, string) (vfs.Dir, error)
}

var (
	// ErrOwned reports that another live attempt on this node owns a member
	// volume and the new attempt does not supersede it.
	ErrOwned = errors.New("transition: volume owned by another attempt")
	// ErrLogFull reports a log at its record cap: NEEDS_OPERATOR(step-log-full).
	ErrLogFull = errors.New("transition: step log full")
)

// recordCap is MaxRecords; tests lower it.
var recordCap = MaxRecords

// Store keeps the attempts and volumes logs of one cluster. Calls are
// serialized: one decision per closure at a time on this node.
type Store struct {
	mu      sync.Mutex
	backend Backend
	cluster record.UUID
	durable map[string]bool // the logs that this Store made durable (settle)
}

// NewStore binds a store to a control root and cluster. It creates nothing.
func NewStore(b Backend, cluster record.UUID) (*Store, error) {
	if b == nil || !cluster.Valid() {
		return nil, errors.New("transition: store needs a backend and cluster")
	}
	return &Store{backend: b, cluster: cluster, durable: map[string]bool{}}, nil
}

func (s *Store) root() string { return Directory + "/" + s.cluster.String() }
func (s *Store) attemptDir(a record.UUID) string {
	return s.root() + "/attempts/" + a.String()
}
func (s *Store) volumeDir(v record.UUID) string { return s.root() + "/volumes/" + v.String() }

// Log is one attempt's step record, owned by one controller launch.
type Log struct {
	store   *Store
	dir     string
	attempt record.UUID
	launch  record.Launch
	records []Record
	last    record.Hash
	err     error
}

// Attempt returns the recovery ID.
func (l *Log) Attempt() record.UUID { return l.attempt }

// Header returns the attempt header of ordinal 1.
func (l *Log) Header() AttemptHeader { return *l.records[0].Header }

// Records returns a copy of the records in ordinal order.
func (l *Log) Records() []Record { return slices.Clone(l.records) }

// Create writes the ATTEMPT record of a new attempt, then claims every member
// volume. A member owned by a live attempt that h does not supersede is
// ErrOwned and writes nothing. launches are the pair, whom the attempt will ask, and who else is known to need a close; they
// stay in the ATTEMPT record for Launches.
func (s *Store) Create(ctx context.Context, attempt record.UUID, ctrl record.Launch, h AttemptHeader, launches ...record.Launch) (*Log, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !attempt.Valid() || slices.Contains(h.Supersedes, attempt) || slices.ContainsFunc(launches, func(l record.Launch) bool { return !l.Node.Valid() || !l.Incarnation.Valid() }) {
		return nil, errors.New("transition: invalid attempt")
	}
	if _, err := s.backend.Stat(ctx, s.attemptDir(attempt)); err == nil {
		return nil, fmt.Errorf("transition: attempt %v exists", attempt)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	for _, v := range h.Members {
		owner, ok, err := s.owner(ctx, v)
		if err != nil {
			return nil, err
		}
		if ok && !slices.Contains(h.Supersedes, owner) {
			return nil, fmt.Errorf("%w: %v by %v", ErrOwned, v, owner)
		}
	}
	l := &Log{store: s, dir: s.attemptDir(attempt), attempt: attempt, launch: ctrl}
	if err := s.ensureDir(ctx, l.dir); err != nil {
		return nil, err
	}
	hc := h
	if err := l.append(ctx, Record{Type: TypeAttempt, Header: &hc, Evidence: launchEvidence(launches)}); err != nil {
		return nil, err
	}
	if err := s.claim(ctx, l); err != nil {
		return nil, err
	}
	return l, nil
}

// Load verifies an existing attempts log in full and binds it to the current
// controller launch. It finishes an interrupted volume claim. An attempt that
// lost a member volume to a superseding attempt gets a SUPERSEDED record.
func (s *Store) Load(ctx context.Context, attempt record.UUID, ctrl record.Launch) (*Log, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := &Log{store: s, dir: s.attemptDir(attempt), attempt: attempt, launch: ctrl}
	recs, last, err := s.readLog(ctx, l.dir, true)
	if err != nil {
		return nil, err
	}
	for _, r := range recs {
		if r.Attempt != attempt {
			return nil, damaged(l.dir, fmt.Errorf("%w: foreign attempt in log", ErrCorrupt))
		}
	}
	if err := checkTriggerSteps(recs); err != nil {
		return nil, damaged(l.dir, err)
	}
	l.records, l.last = recs, last
	if terminal(recs) {
		return l, nil
	}
	if err := s.claim(ctx, l); err != nil {
		return nil, err
	}
	return l, nil
}

// Owner returns the live attempt that owns volume on this node, if any.
func (s *Store) Owner(ctx context.Context, volume record.UUID) (record.UUID, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.owner(ctx, volume)
}

// Header is what an attempt of this node began with. It changes nothing.
func (s *Store) Header(ctx context.Context, attempt record.UUID) (AttemptHeader, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	recs, err := s.read(ctx, s.attemptDir(attempt), true)
	if err != nil {
		return AttemptHeader{}, err
	}
	return *recs[0].Header, nil
}

func terminal(recs []Record) bool {
	t := recs[len(recs)-1].Type
	return t == TypeFinished || t == TypeSuperseded
}

// owner is the attempt of the last volume INTENT without a later SUPERSEDED
// for it, unless that attempt's own log is terminal.
func (s *Store) owner(ctx context.Context, volume record.UUID) (record.UUID, bool, error) {
	recs, err := s.read(ctx, s.volumeDir(volume), false)
	if err != nil || len(recs) == 0 {
		return record.UUID{}, false, err
	}
	last := recs[len(recs)-1]
	if last.Type != TypeIntent {
		return record.UUID{}, false, nil
	}
	own, err := s.read(ctx, s.attemptDir(last.Attempt), true)
	if errors.Is(err, fs.ErrNotExist) {
		return record.UUID{}, false, nil
	}
	if err != nil {
		return record.UUID{}, false, err
	}
	if terminal(own) {
		return record.UUID{}, false, nil
	}
	return last.Attempt, true, nil
}

// claim makes l the owner of each member volume, superseding owners listed
// in the header. A member taken by another attempt supersedes l.
func (s *Store) claim(ctx context.Context, l *Log) error {
	h := l.Header()
	for _, v := range h.Members {
		vl, err := s.volumeLog(ctx, v, l.launch)
		if err != nil {
			return err
		}
		if lost(vl.records, l.attempt) {
			return l.append(ctx, Record{Type: TypeSuperseded})
		}
		owner, ok, err := s.owner(ctx, v)
		switch {
		case err != nil:
			return err
		case ok && owner == l.attempt:
			continue
		case ok && !slices.Contains(h.Supersedes, owner):
			return fmt.Errorf("%w: %v by %v", ErrOwned, v, owner)
		case ok:
			if err := vl.appendFor(ctx, owner, Record{Type: TypeSuperseded}); err != nil {
				return err
			}
		}
		if err := vl.appendFor(ctx, l.attempt, Record{Type: TypeIntent}); err != nil {
			return err
		}
	}
	return nil
}

// lost reports a SUPERSEDED record naming attempt in a volume log.
func lost(recs []Record, attempt record.UUID) bool {
	return slices.ContainsFunc(recs, func(r Record) bool { return r.Type == TypeSuperseded && r.Attempt == attempt })
}

func (s *Store) volumeLog(ctx context.Context, v record.UUID, ctrl record.Launch) (*Log, error) {
	l := &Log{store: s, dir: s.volumeDir(v), launch: ctrl}
	recs, last, err := s.readLog(ctx, l.dir, false)
	if err != nil {
		return nil, err
	}
	if len(recs) == 0 {
		if err := s.ensureDir(ctx, l.dir); err != nil {
			return nil, err
		}
	}
	l.records, l.last = recs, last
	return l, nil
}

func (l *Log) appendFor(ctx context.Context, attempt record.UUID, r Record) error {
	saved := l.attempt
	l.attempt = attempt
	defer func() { l.attempt = saved }()
	return l.append(ctx, r)
}

// commit is append under the store lock, so a concurrent Create or Owner
// never reads a record file that is being written. The controller uses it;
// store methods already hold the lock and call append.
func (l *Log) commit(ctx context.Context, r Record) error {
	l.store.mu.Lock()
	defer l.store.mu.Unlock()
	return l.append(ctx, r)
}

// append completes, validates, writes and syncs the next record. A failure is
// sticky: the log refuses further appends and the file is preserved.
func (l *Log) append(ctx context.Context, r Record) error {
	if l.err != nil {
		return l.err
	}
	if len(l.records) >= recordCap {
		return ErrLogFull
	}
	r.Cluster, r.Attempt, r.Controller = l.store.cluster, l.attempt, l.launch
	r.Ordinal, r.Previous = uint64(len(l.records))+1, nil
	if r.Ordinal > 1 {
		prev := l.last
		r.Previous = &prev
	}
	raw, err := Encode(r)
	if err != nil {
		return err
	}
	if err := l.store.write(ctx, l.dir, recordName(r.Ordinal), raw); err != nil {
		delete(l.store.durable, l.dir) // the record can be there without being durable
		l.err = fmt.Errorf("transition: append failed, log preserved: %w", err)
		return l.err
	}
	l.records = append(l.records, r)
	l.last = sha256.Sum256(raw)
	return nil
}

func recordName(ordinal uint64) string { return fmt.Sprintf("r%020d.hfsntrx", ordinal) }

func parseName(name string) (uint64, bool) {
	digits, ok := strings.CutPrefix(name, "r")
	digits, ok2 := strings.CutSuffix(digits, ".hfsntrx")
	if !ok || !ok2 || len(digits) != 20 {
		return 0, false
	}
	n, err := strconv.ParseUint(digits, 10, 64)
	return n, err == nil && n > 0
}

// ensureDir creates each missing component of a private 0700 path below the
// control root; an existing component must be a 0700 directory (Stat rejects
// symlinks). It syncs the parent of each, also of one that exists: an earlier
// process may have ended between the two.
func (s *Store) ensureDir(ctx context.Context, dir string) error {
	parts := strings.Split(dir, "/")
	for i := range parts {
		p, parent := strings.Join(parts[:i+1], "/"), "."
		if i > 0 {
			parent = strings.Join(parts[:i], "/")
		}
		info, err := s.backend.Stat(ctx, p)
		if errors.Is(err, fs.ErrNotExist) {
			if err := s.backend.Mkdir(ctx, p, 0o700); err != nil {
				return err
			}
		} else if err != nil {
			return err
		} else if !info.Mode.IsDir() || info.Mode.Perm() != 0o700 {
			return fmt.Errorf("%w: %s is not a private directory", ErrCorrupt, p)
		}
		if err := s.backend.SyncDir(ctx, parent); err != nil {
			return err
		}
	}
	return nil
}

// tempSuffix marks a record that has not got its name yet. A process that ended in between leaves
// one. Nothing relied on it: no reader takes it for a record, and the next record of that number
// replaces it.
const tempSuffix = ".tmp"

// write gives the record its name only when its bytes are synced. Else a power cut could leave a
// torn one, and no attempt over the volume could begin at this node any more.
//
// A rename replaces what is there. So the look for the name and the rename are one thing for every
// Store over this root, also in another process: each takes the lock of the log's directory for
// them. The one that comes second finds the name, or the lock held, and is refused with nothing
// written; it has read a log that is not the newest.
func (s *Store) write(ctx context.Context, dir, name string, data []byte) error {
	lock, err := s.backend.LockDir(ctx, dir)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	name = dir + "/" + name
	if _, err := s.backend.Stat(ctx, name); !errors.Is(err, fs.ErrNotExist) {
		return errors.Join(fmt.Errorf("transition: %s: %w", name, fs.ErrExist), err)
	}
	return vfs.PublishFile(ctx, s.backend, name+tempSuffix, name, data, nil)
}

// checkTriggerSteps fails closed on a record whose step is outside the
// attempt's trigger set (R10 step list), and on an I7 INTENT or COMPLETE
// recorded both with and without an instance.
func checkTriggerSteps(recs []Record) error {
	steps := StepsFor(recs[0].Header.Trigger)
	forms := map[bool]bool{}
	for _, r := range recs[1:] {
		if r.Step == 0 {
			continue
		}
		if _, i := stepIn(steps, r.Step); i < 0 {
			return fmt.Errorf("%w: step %d outside the trigger's step set", ErrCorrupt, r.Step)
		}
		if r.Step == codeI7 && (r.Type == TypeIntent || r.Type == TypeComplete) {
			forms[r.Instance != nil] = true
		}
	}
	if len(forms) > 1 {
		return fmt.Errorf("%w: I7 with and without instance", ErrCorrupt)
	}
	return nil
}
