package normalnode

// The base of an authority with transactions, as a file (r15, 7e; docs/spec/Transactions/16-the-takeover-of-a-daemon.md, item 8). It has
// the name, the place and the command of the base without them (successor_base.go), and what keepstore.Give writes: the evidence that the
// authority began from, and one start. The node that was not of the pair takes both into its own stores.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"golang.org/x/sys/unix"
)

// ownStores are those of this node, that of the starts nil if it makes none.
func (r *runsConfig) ownStores() (kept *keepstore.Takeovers, starts *keepstore.Starts, err error) {
	kept, ok := r.takeovers.(*keepstore.Takeovers)
	if !ok || kept == nil {
		return nil, nil, fmt.Errorf("normalnode: this node has no store of its own for what an authority began from: %w", fsapi.Unsupported)
	}
	if r.starts != nil {
		starts = r.starts.store
	}
	return kept, starts, nil
}

// saveRuns writes the base of the installed authority hash. It is the same at each node that has the same agreed start. A later one can
// have a later start, so one that is there is replaced.
func (n *Node) saveRuns(ctx context.Context, hash record.Hash) ([]string, error) {
	kept, starts, err := n.repl.roles.cfg.runs.ownStores()
	if err != nil {
		return nil, err
	}
	s := n.takeover.successors
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok, err := s.load(hash); err != nil || !ok {
		return nil, errors.Join(fmt.Errorf("%w: %s", ErrSuccessorAbsent, s.path(hash)), err)
	}
	if err := s.sweepOf(baseTempInfix); err != nil {
		return nil, err
	}
	temp, err := writesPrivateTemp(s.name+baseTempInfix, func(w io.Writer) error { return keepstore.Give(ctx, w, hash, kept, starts) }, s.syncFile)
	if err != nil {
		return nil, err
	}
	if err := s.rename(temp, s.BasePath(hash)); err != nil {
		return nil, errors.Join(fmt.Errorf("base: %w", err), os.Remove(temp))
	}
	return []string{s.path(hash), s.BasePath(hash)}, s.syncNames(filepath.Dir(s.name))
}

// brought takes the base that a person put beside the authority file, and gives the evidence in it. ok is false if there is none.
func (n *Node) brought(ctx context.Context, hash record.Hash) (t origintxn.Takeover, ok bool, err error) {
	s := n.takeover.successors
	if s == nil {
		return t, false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	f, _, err := s.openBase(hash)
	if err != nil || f == nil {
		return t, false, err
	}
	defer func() { _ = f.Close() }()
	kept, starts, err := n.repl.roles.cfg.runs.ownStores()
	if err != nil {
		return t, false, err
	}
	switch err := keepstore.Take(ctx, f, hash, kept, starts); {
	case errors.Is(err, keepstore.ErrHandover) || errors.Is(err, keepstore.ErrDiffer): // nothing of the file is kept
		return t, false, fmt.Errorf("%w: %s: %w", ErrBaseFile, s.BasePath(hash), err)
	case err != nil: // of the store: the file can be good, and another copy of it would not help
		return t, false, fmt.Errorf("normalnode: take the base %s into the store of this node: %w", s.BasePath(hash), err)
	}
	return kept.Load(ctx, hash)
}

// openBase opens the base of that successor, nil if there is none. The caller has mu.
func (s *SuccessorFiles) openBase(successor record.Hash) (_ *os.File, st unix.Stat_t, _ error) {
	path := s.BasePath(successor)
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) {
		return nil, st, nil
	}
	if err != nil {
		return nil, st, fmt.Errorf("%w: %s: %w", ErrBaseFile, path, err)
	}
	f := os.NewFile(uintptr(fd), path)
	if err = unix.Fstat(fd, &st); err == nil {
		err = checkPrivateUpTo(st, maxBaseBytes)
	}
	if err != nil {
		return nil, st, errors.Join(fmt.Errorf("%w: %s: %w", ErrBaseFile, path, err), f.Close())
	}
	return f, st, nil
}
