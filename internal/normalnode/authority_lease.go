package normalnode

import (
	"context"
	"errors"
	"fmt"
	"sync"
)

// authorityLease is this node's part of the E4 retention lease (task fb5;
// docs/spec/Checkpoints-W3-daemon-retention.md, "The authority lease"): while
// a retention pass holds it, no authority is installed, uninstalled or
// replaced here. One pass holds it at a time. A change has priority: it
// cancels the pass, waits until it has ended and keeps new ones out until the
// change is done. Changes do not exclude each other; Replication's lock does.
// An accepted promise ends the authority too, but it must not wait: it only
// interrupts the pass.
//
// A holder must not start a change of the same Replication, and a change must
// not wait for a pass by other means. Take it before Replication's lock.
type authorityLease struct {
	mu      sync.Mutex
	changes int // running or waiting
	waits   int // of these, waiting for holder
	holder  *authorityHold
}

type authorityHold struct {
	ctx    context.Context
	cancel context.CancelCauseFunc
	ended  chan struct{}
}

var (
	errAuthorityChange = errors.New("normalnode: the installed authority is changing")
	errAuthorityLeased = errors.New("normalnode: another retention pass holds the authority")
	errReturning       = fmt.Errorf("%w: a node comes back", errAuthorityChange) // a pass gives way
	errAuthorityFloor  = fmt.Errorf("%w: the promise floor changed or closes it", errAuthorityChange)
)

// take gives one pass the lease or refuses at once. The pass runs under the
// returned context, whose cause is an errAuthorityChange once a change waits or
// the promise floor changed, and calls release after its last write.
func (l *authorityLease) take(ctx context.Context) (held context.Context, release func(), err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	switch {
	case l.changes > 0:
		return nil, nil, errAuthorityChange
	case l.holder != nil:
		return nil, nil, errAuthorityLeased
	}
	held, cancel := context.WithCancelCause(ctx)
	h := &authorityHold{ctx: held, cancel: cancel, ended: make(chan struct{})}
	l.holder = h
	return held, sync.OnceFunc(func() {
		l.mu.Lock()
		l.holder = nil
		l.mu.Unlock()
		cancel(nil)
		close(h.ended)
	}), nil
}

// takeOver is take for a step of a node that comes back: it interrupts the running pass and
// waits until that has ended. A refusal would be the last word on that node, and a pass can
// take longer than the step may.
func (l *authorityLease) takeOver(ctx context.Context) (held context.Context, release func(), err error) {
	for {
		held, release, err = l.take(ctx)
		if !errors.Is(err, errAuthorityLeased) {
			return held, release, err
		}
		l.mu.Lock()
		h := l.holder
		l.mu.Unlock()
		if h == nil {
			continue
		}
		h.cancel(errReturning)
		select {
		case <-h.ended:
		case <-ctx.Done():
			return nil, nil, fmt.Errorf("%w: %w", err, ctx.Err())
		}
	}
}

// owns checks the exact context returned by take. A simultaneous holder
// of the lease does not protect another caller's inventory.
func (l *authorityLease) owns(ctx context.Context) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.holder != nil && l.holder.ctx == ctx && ctx.Err() == nil
}

// taken reports whether a pass or a capture holds the lease.
func (l *authorityLease) taken() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.holder != nil
}

// waiting counts the changes that wait for the running pass.
func (l *authorityLease) waiting() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.waits
}

// interrupt stops the running pass at its next step and waits for nothing: the
// promise floor changed. It keeps no pass out; each one asks the floor itself,
// after take. A change of the floor that leaves the authority open costs a
// retry.
func (l *authorityLease) interrupt(cause error) {
	l.mu.Lock()
	h := l.holder
	l.mu.Unlock()
	if h != nil {
		h.cancel(cause)
	}
}

// change waits for the running pass to end and keeps others out until done. It
// fails when ctx has ended by then, with or without a wait; then nothing may
// be changed.
func (l *authorityLease) change(ctx context.Context) (done func(), err error) {
	l.mu.Lock()
	l.changes++
	h := l.holder
	if h != nil {
		l.waits++
	}
	l.mu.Unlock()
	done = sync.OnceFunc(func() {
		l.mu.Lock()
		l.changes--
		l.mu.Unlock()
	})
	if h != nil {
		h.cancel(errAuthorityChange)
		select {
		case <-h.ended:
		case <-ctx.Done():
		}
		l.mu.Lock()
		l.waits--
		l.mu.Unlock()
	}
	if err := ctx.Err(); err != nil { // also when the pass ended first
		done()
		return nil, err
	}
	return done, nil
}
