package vfs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"syscall"
)

// ErrLocked reports a directory that another holder has locked.
var ErrLocked = errors.New("the directory is locked by another user")

// Locker gives a directory to one holder at a time, until Close of the lock.
// LockDir never waits. The lock is advisory: only other LockDir calls see it.
// It does not outlive the process. On OS it is flock(2) on the directory, so
// it also holds between two processes and between two OS roots of one tree.
type Locker interface {
	LockDir(context.Context, string) (io.Closer, error)
}

var (
	_ Locker = (*OS)(nil)
	_ Locker = (*Simulator)(nil)
)

// LockDir implements Locker.
func (s *OS) LockDir(ctx context.Context, name string) (io.Closer, error) {
	d, err := s.OpenDir(ctx, name)
	if err != nil {
		return nil, err
	}
	err = syscall.Flock(int(d.(*osDir).file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		err = ErrLocked
	}
	if err != nil {
		return nil, errors.Join(fmt.Errorf("lock %s: %w", name, err), d.Close())
	}
	return d, nil
}

// memLock is a held lock of the simulator; a crash ends all of them.
type memLock struct {
	sim *Simulator
	id  int
}

// LockDir implements Locker.
func (s *Simulator) LockDir(ctx context.Context, name string) (io.Closer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	node, err := s.lookup(name)
	if err != nil {
		return nil, err
	}
	if !node.dir {
		return nil, pathError("lock", name, syscall.ENOTDIR)
	}
	if s.locks[node.id] != nil {
		return nil, fmt.Errorf("lock %s: %w", name, ErrLocked)
	}
	if s.locks == nil {
		s.locks = map[int]*memLock{}
	}
	l := &memLock{sim: s, id: node.id}
	s.locks[node.id] = l
	return l, nil
}

func (l *memLock) Close() error {
	l.sim.mu.Lock()
	defer l.sim.mu.Unlock()
	if l.sim.locks[l.id] == l {
		delete(l.sim.locks, l.id)
	}
	return nil
}
