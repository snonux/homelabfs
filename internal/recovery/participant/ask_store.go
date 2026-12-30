package participant

// The controller's log of its asks on the disk of its node (T9, slice 9a, task ad5;
// docs/spec/Takeover/18-building-the-controller.md, "The log of the asks"). What is written and
// how it is read back is here; what the log means for an attempt is in ask_log.go. The daemon opens one only for
// a takeover with the keys of a controller (internal/daemoncli/takeovercontrol.go).
import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"slices"
	"strings"
	"sync"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// AskDirectory is the log's directory in the control root of the controller's node:
//
//	asks-v1/<cluster>/<attempt>/a<ordinal20>.hfsnask
const AskDirectory = "asks-v1"

const (
	askStem   = "asks-v"
	askSuffix = ".hfsnask"
)

// The bounds of one attempt and of all; a test lowers them. The last record of an attempt is kept
// for its end.
var (
	maxAskRecords  = 4096
	maxAskAttempts = 4096
)

var (
	// ErrAskLogFailed: an append failed, or nobody knows how it ended. The log gives and takes
	// nothing until Reconcile.
	ErrAskLogFailed = errors.New("participant: the log of the asks failed")
	// ErrAskLogFull: a person decides; nothing is removed by itself.
	ErrAskLogFull = errors.New("participant: the log of the asks is full")
)

// AskStore keeps what this node's controller asked and was told. Records are only added. From
// OpenAskStore to Close it holds the lock of its directory, so it is the only writer.
type AskStore struct {
	tree
	mu       sync.Mutex // held over the syncs of a record
	cluster  record.UUID
	self     record.Launch
	lock     io.Closer // nil once closed
	attempts map[record.UUID]*askAttempt
	failed   error
	// pending is the record whose append failed. What it says is known only here, until
	// Reconcile has it on the disk.
	pending *askRecord
	// late are the replies that came while the log was failed. They follow pending.
	late []askRecord
}

// OpenAskStore reads the whole log for the controller of launch self. Anything in it that it does
// not know, or that is damaged, refuses the log: which registry revision a node keeps would then
// not be known. Nothing is changed or removed. Before it trusts a name or a byte it syncs it.
func OpenAskStore(ctx context.Context, root Root, cluster record.UUID, self record.Launch) (_ *AskStore, err error) {
	if root == nil || !cluster.Valid() || !validLaunch(self) {
		return nil, fmt.Errorf("%w: configuration of the log of the asks", ErrInvalid)
	}
	if err := root.Mkdir(ctx, AskDirectory, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	s := &AskStore{tree: tree{root}, cluster: cluster, self: self}
	if s.lock, err = root.LockDir(ctx, AskDirectory); err != nil {
		return nil, err
	}
	if s.attempts, err = s.load(ctx); err != nil {
		return nil, errors.Join(err, s.Close())
	}
	return s, nil
}

// ReadAsks gives what the log has of each attempt, for a node whose controller has not opened it. It takes no lock and
// writes nothing. Every attempt counts as one of an earlier launch. Without a directory there is none.
func ReadAsks(ctx context.Context, root Root, cluster record.UUID) ([]AskedAttempt, error) {
	s := &AskStore{tree: tree{root}, cluster: cluster}
	if _, err := root.Stat(ctx, AskDirectory); errors.Is(err, fs.ErrNotExist) {
		return nil, s.newerElsewhere(ctx, askStem, AskDirectory)
	} else if err != nil {
		return nil, err
	}
	var err error
	if s.attempts, err = s.load(ctx); err != nil {
		return nil, err
	}
	return s.asked(), nil
}

// Close gives the directory back. The log then gives and takes nothing more.
func (s *AskStore) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lock == nil {
		return nil
	}
	lock := s.lock
	s.lock = nil
	return lock.Close()
}

func (s *AskStore) dir() string { return AskDirectory + "/" + s.cluster.String() }

func (s *AskStore) attemptDir(id record.UUID) string { return s.dir() + "/" + id.String() }

func askName(ordinal uint64) string { return fmt.Sprintf("a%020d%s", ordinal, askSuffix) }

func (s *AskStore) load(ctx context.Context) (map[record.UUID]*askAttempt, error) {
	if err := s.newerElsewhere(ctx, askStem, AskDirectory); err != nil {
		return nil, err
	}
	clusters, err := s.dirs(ctx, AskDirectory)
	if err != nil {
		return nil, err
	}
	out := map[record.UUID]*askAttempt{}
	for _, c := range clusters {
		if c != s.cluster {
			return nil, &Damaged{AskDirectory + "/" + c.String(), corrupt("asks of another cluster")}
		}
		ids, err := s.dirs(ctx, s.dir())
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			a, err := s.loadAttempt(ctx, id)
			if errors.Is(err, ErrCorrupt) {
				return nil, &Damaged{s.attemptDir(id), err}
			} else if err != nil {
				return nil, fmt.Errorf("asks of attempt %v: %w", id, err)
			}
			if len(a.hashes) > 0 { // else its first record was never whole
				out[id] = a
			}
		}
	}
	return out, nil
}

// loadAttempt reads the records in their order. A row with a hole is damage. One that lost its
// end, as an older copy that was put back, cannot be told from a whole one.
func (s *AskStore) loadAttempt(ctx context.Context, id record.UUID) (*askAttempt, error) {
	dir := s.attemptDir(id)
	entries, err := s.list(ctx, dir)
	if err != nil {
		return nil, err
	}
	files := map[uint64]vfs.Info{}
	for _, e := range entries {
		name, unfinished := strings.CutSuffix(e.Name, tmpSuffix)
		n, err := askOrdinal(name)
		if err != nil || unfinished && !e.Info.Mode.IsRegular() {
			return nil, corrupt("unexpected entry " + dir + "/" + e.Name)
		}
		if !unfinished { // one that is has never been renamed, so nothing relied on it
			files[n] = e.Info
		}
	}
	a := newAskAttempt()
	for n := uint64(1); n <= uint64(len(files)); n++ {
		info, ok := files[n]
		if !ok {
			return nil, corrupt("no " + askName(n))
		}
		if err := s.loadRecord(ctx, a, id, n, info); err != nil {
			return nil, fmt.Errorf("%s: %w", askName(n), err)
		}
	}
	if a.found.Controller != s.self {
		a.forget()
	}
	return a, nil
}

func (s *AskStore) loadRecord(ctx context.Context, a *askAttempt, id record.UUID, n uint64, info vfs.Info) error {
	raw, damage, err := s.read(ctx, s.dir()+"/"+id.String()+"/"+askName(n), info, maxAskBytes)
	if err := errors.Join(err, damage); err != nil {
		return err
	}
	return a.take(raw, s.cluster, id, n)
}

// usable tells why nothing can be read or added. The caller holds s.mu.
func (s *AskStore) usable() error {
	if s.lock == nil {
		return errClosed
	}
	if s.failed != nil {
		return fmt.Errorf("%w: %w", ErrAskLogFailed, s.failed)
	}
	return nil
}

// append makes r the next record of its attempt. The caller holds s.mu. A record that may not
// follow is refused and nothing has happened. After any other error the log is failed: also one
// that surely left nothing leaves the disk behind what this process knows.
//
// The end of ctx does not stop a write that began: that would leave a doubt for nothing.
func (s *AskStore) append(ctx context.Context, r askRecord) error {
	if err := s.usable(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	a := s.attempts[r.Attempt]
	if a == nil {
		if a = newAskAttempt(); len(s.attempts) >= maxAskAttempts {
			return ErrAskLogFull
		}
	}
	r.Cluster, r.Ordinal, r.Previous = s.cluster, uint64(len(a.hashes))+1, a.last()
	if err := a.allows(r); err != nil {
		return err
	}
	if n := len(a.hashes) + 1; n > maxAskRecords || n == maxAskRecords && r.Kind != askEnd {
		return ErrAskLogFull
	}
	raw, err := encodeAsk(r)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	return s.write(context.WithoutCancel(ctx), a, r, raw)
}

func (s *AskStore) write(ctx context.Context, a *askAttempt, r askRecord, raw []byte) error {
	dir := s.attemptDir(r.Attempt)
	name := dir + "/" + askName(r.Ordinal)
	err := s.ensureDirs(ctx, AskDirectory, s.dir(), dir)
	if err == nil {
		if _, there := s.root.Stat(ctx, name); !errors.Is(there, fs.ErrNotExist) {
			err = errors.Join(fmt.Errorf("%s exists", name), there)
		}
	}
	if err == nil {
		err = vfs.PublishFile(ctx, s.root, name+tmpSuffix, name, raw, nil)
	}
	if err != nil {
		s.failed, s.pending = err, &r
		return fmt.Errorf("%w: %w", ErrAskLogFailed, err)
	}
	a.apply(r, sha256.Sum256(raw))
	s.attempts[r.Attempt] = a
	return nil
}

// Reconcile is the only way on after a failed append: it reads the whole log from the disk again,
// syncs what it finds, and adds the record whose append failed if it is not there. Then a new
// Asker may take the place of the one that stopped. If it fails, the log stays as it is and
// Reconcile can be called again.
//
// A process that ends before that loses what only the failed record said. Its attempt goes no
// further then, and a lost registry revision costs one more round of asks, no safety.
func (s *AskStore) Reconcile(ctx context.Context) error { return s.reconcile(ctx, nil) }

// Reopen is Reconcile for a command of a person, who may have moved a damaged attempt out of the control root:
// one whose directory is gone is forgotten, with all that only this process knew of it, as a new start of the
// daemon would forget it. Every other attempt has to be there in full. It gives those that it forgot, also with an error.
func (s *AskStore) Reopen(ctx context.Context) (forgot []record.UUID, err error) {
	err = s.reconcile(ctx, func(ctx context.Context) (err error) {
		forgot, err = s.forgetMoved(ctx)
		return err
	})
	return forgot, err
}

func (s *AskStore) reconcile(ctx context.Context, first func(context.Context) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lock == nil {
		return errClosed
	}
	found, err := s.load(ctx)
	if err == nil && first != nil {
		err = first(ctx)
	}
	if err == nil {
		err = s.compare(found)
	}
	if err != nil {
		if s.failed == nil {
			s.failed = err
		}
		return fmt.Errorf("%w: %w", ErrAskLogFailed, err)
	}
	p := s.pending
	if p != nil {
		if a := found[p.Attempt]; a != nil && uint64(len(a.hashes)) == p.Ordinal {
			p = nil // it is there, and compare saw that it is this one
		}
	}
	s.attempts, s.failed, s.pending = found, nil, nil
	if p != nil {
		err = s.append(context.WithoutCancel(ctx), *p)
		if err != nil && s.failed == nil { // refused, though nothing changed: what p says is still not on the disk
			s.failed, s.pending = err, p
		}
	}
	for err == nil && len(s.late) > 0 {
		r := s.late[0]
		s.late = s.late[1:]
		if refused := s.reply(ctx, r); s.failed != nil {
			err = refused
		}
	}
	return err
}

// forgetMoved forgets each attempt that was on the disk and has no directory there any more.
func (s *AskStore) forgetMoved(ctx context.Context) (forgot []record.UUID, err error) {
	for _, id := range s.order() {
		if _, err := s.root.Stat(ctx, s.attemptDir(id)); err == nil {
			continue
		} else if !errors.Is(err, fs.ErrNotExist) {
			return forgot, err
		}
		delete(s.attempts, id)
		forgot = append(forgot, id)
		if s.pending != nil && s.pending.Attempt == id {
			s.pending = nil
		}
		s.late = slices.DeleteFunc(s.late, func(r askRecord) bool { return r.Attempt == id })
	}
	return forgot, nil
}

// reply adds what a node said. The caller holds s.mu. The end of ctx never stops it, and a registry revision
// that a node keeps is on the disk after it, or the log is failed: else the next attempt would reserve
// against what this process was told.
func (s *AskStore) reply(ctx context.Context, r askRecord) error {
	if s.lock != nil && s.failed != nil {
		s.late = append(s.late, r)
	}
	a, err := s.attempt(r.Attempt)
	if errors.Is(err, ErrAttemptOver) && s.attempts[r.Attempt].raises(r) {
		err = nil
	}
	if err != nil {
		return err
	}
	if a != nil && r.Kind == askGone && a.asks[r.key()] != nil && a.asks[r.key()].gone {
		return nil
	}
	err = s.append(context.WithoutCancel(ctx), r)
	if err != nil && s.failed == nil && r.End.Floor.Revision > 0 && !errors.Is(err, ErrInvalid) { // no node says an invalid one
		s.failed, s.pending = err, &r
		err = fmt.Errorf("%w: %w", ErrAskLogFailed, err)
	}
	return err
}

// compare holds the disk against what this process knows was synced: all of it is there, and
// nothing else but the record that failed.
func (s *AskStore) compare(found map[record.UUID]*askAttempt) error {
	ids := maps.Clone(found)
	maps.Copy(ids, s.attempts)
	for id := range ids {
		var had, has []record.Hash
		if a := s.attempts[id]; a != nil {
			had = a.hashes
		}
		if a := found[id]; a != nil {
			has = a.hashes
		}
		if p := s.pending; p != nil && p.Attempt == id && len(has) == len(had)+1 {
			raw, err := encodeAsk(*p)
			if err != nil {
				return err
			}
			had = append(slices.Clone(had), sha256.Sum256(raw))
		}
		if !slices.Equal(had, has) {
			return &Damaged{s.attemptDir(id), corrupt(fmt.Sprintf("the disk has %d records of attempt %v, and other ones than the %d that were synced", len(has), id, len(had)))}
		}
	}
	return nil
}

// last is the hash of the newest record, zero before the first.
func (a *askAttempt) last() record.Hash {
	if len(a.hashes) == 0 {
		return record.Hash{}
	}
	return a.hashes[len(a.hashes)-1]
}
