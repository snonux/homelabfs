package participant

// Which authorities the stored answers of this node hold (T6 slice 6a, task ad5;
// docs/spec/Takeover/12-participant-messages.md, "A stored answer holds the node").

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// ErrGatesStopped: this node answered a step about the authority, or this launch began one, so
// its rights under it are stopped for good. Only a successor opens them.
var ErrGatesStopped = errors.New("participant: a takeover step stopped the gates under this authority")

// ErrGatesUnanswered is an ErrGatesStopped without a stored answer: this launch stopped the
// gates and no answer about them is on the disk, so the next launch does not know of it.
var ErrGatesUnanswered = fmt.Errorf("%w, and no answer of it is stored", ErrGatesStopped)

// Gates is what the stored answers say about the authorities of a node. The zero value holds
// none.
type Gates struct {
	stopped map[record.Hash]stop // by predecessor
	unread  error
}

// stop is one attempt that stopped the gates under a predecessor, one that answered if any did.
type stop struct {
	attempt  record.UUID
	answered bool
}

// Held is nil only if no answer names authority and every answer could be read. One that
// could not may be about any authority. The error is ErrGatesStopped, or has the cause. An
// ErrGatesUnanswered comes with the cause, since a new start may find an answer there.
func (g Gates) Held(authority record.Hash) error {
	switch s, ok := g.stopped[authority]; {
	case ok && s.answered:
		return fmt.Errorf("%w: attempt %s", ErrGatesStopped, s.attempt)
	case ok:
		return errors.Join(fmt.Errorf("%w: attempt %s", ErrGatesUnanswered, s.attempt), g.unread)
	}
	return g.unread
}

// add notes an answer. Every step of it stopped the rights under its predecessors, whatever
// its outcome.
func (g *Gates) add(a Answer) {
	for _, r := range a.Results {
		g.stop(r.Predecessor, stop{a.Key.Attempt, true})
	}
}

func (g *Gates) stop(predecessor record.Hash, by stop) {
	if g.stopped == nil {
		g.stopped = map[record.Hash]stop{}
	}
	if old, ok := g.stopped[predecessor]; !ok || by.answered && !old.answered {
		g.stopped[predecessor] = by
	}
}

// stopping notes that r stops the rights under its predecessors now. This launch stays held
// also if r gets no answer; the next one asks only what is stored.
func (s *Store) stopping(r Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.shown.Lock()
	defer s.shown.Unlock()
	for _, c := range r.Closes {
		s.gates.stop(c.Predecessor, stop{r.Key.Attempt, false})
		s.trace(r.Key.Attempt).stopped[c.Predecessor] = true
	}
}

// Known tells whether every answer could be read.
func (g Gates) Known() bool { return g.unread == nil }

// Held is Gates.Held of what the Store has now. After a write with an uncertain end it does
// not know its own answers, and after Close nothing. It waits for no answer that is being stored:
// what that one is about has stopped before (C69).
func (s *Store) Held(authority record.Hash) error {
	s.shown.Lock()
	defer s.shown.Unlock()
	g := s.gates
	if s.failed != nil {
		g.unread = errors.Join(g.unread, fmt.Errorf("%w: %w", ErrFailed, s.failed))
	}
	if s.lock == nil {
		g.unread = errors.Join(g.unread, errClosed)
	}
	return g.Held(authority)
}

// answersOfOne is what one attempt stores, one for each step (isStep).
const answersOfOne = 4

// TakesAttempt is Takes, and ErrFull too if this Store has no room for all answers of one attempt against authority, so that none begins that would
// stop behind its first ones. Once this node answered one against it or stopped for it, only a full Store counts: that attempt goes on.
func (s *Store) TakesAttempt(authority record.Hash) error {
	if err := s.Takes(); err != nil {
		return err
	}
	s.shown.Lock()
	defer s.shown.Unlock()
	n := s.damaged
	for _, t := range s.traces {
		if t.answered[authority] || t.stopped[authority] {
			return nil
		}
		n += len(t.steps)
	}
	if n+answersOfOne > maxAnswers {
		return fmt.Errorf("%w: it has %d, and no room for the %d of one attempt", ErrFull, n, answersOfOne)
	}
	return nil
}

// Takes is why this Store can store no answer any more, or nil: a write ended uncertainly, it is closed, or it is
// full. Held names none of them beside an answer that is there. It waits for no answer that is being stored.
func (s *Store) Takes() error {
	s.shown.Lock()
	defer s.shown.Unlock()
	n := s.damaged
	for _, t := range s.traces {
		n += len(t.steps)
	}
	switch {
	case s.failed != nil:
		return fmt.Errorf("%w: %w", ErrFailed, s.failed)
	case s.lock == nil:
		return errClosed
	case n >= maxAnswers:
		return ErrFull
	}
	return nil
}

// Look reads the answers of a node whose Store nobody has open. It writes, syncs and locks
// nothing, and a control root without answers has the zero Gates. An error says that the look
// did not end: then nobody knows, and every authority is held.
func Look(ctx context.Context, root LookRoot, cluster, node record.UUID) (Gates, error) {
	if root == nil || !cluster.Valid() || !node.Valid() {
		return Gates{}, fmt.Errorf("%w: store configuration", ErrInvalid)
	}
	only := lookOnly{root}
	s := newStore(only, cluster, node)
	if r, ok := root.(namer); ok {
		s.root = lookNames{only, r}
	}
	if err := s.newerElsewhere(ctx, directoryStem, Directory); err != nil {
		return Gates{}, err
	}
	if _, err := root.Stat(ctx, Directory); errors.Is(err, fs.ErrNotExist) {
		return Gates{}, nil
	} else if err != nil {
		return Gates{}, err
	}
	if err := s.load(ctx); err != nil {
		return Gates{}, err
	}
	return s.gates, nil
}

// LookRoot is what Look needs of a control root.
type LookRoot interface {
	vfs.FS
	vfs.Discovery
}

var errLookOnly = errors.New("participant: a look at the answers changes nothing")

// lookOnly is a control root that only reads. A sync is left out: what is read decides only
// that a node does less.
type lookOnly struct{ LookRoot }

func (l lookOnly) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	if flag != os.O_RDONLY {
		return nil, errLookOnly
	}
	f, err := l.LookRoot.Open(ctx, name, flag, mode)
	if err != nil {
		return nil, err
	}
	return lookFile{f}, nil
}

func (lookOnly) SyncDir(context.Context, string) error              { return nil }
func (lookOnly) Rename(context.Context, string, string) error       { return errLookOnly }
func (lookOnly) Unlink(context.Context, string) error               { return errLookOnly }
func (lookOnly) Rmdir(context.Context, string) error                { return errLookOnly }
func (lookOnly) Mkdir(context.Context, string, fs.FileMode) error   { return errLookOnly }
func (lookOnly) LockDir(context.Context, string) (io.Closer, error) { return nil, errLookOnly }

// lookNames is a lookOnly over a root that lists names.
type lookNames struct {
	lookOnly
	namer
}

type lookFile struct{ vfs.File }

func (lookFile) Sync(context.Context) error { return nil }
