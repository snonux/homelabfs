package fencebroker

import (
	"context"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// EndExpired ends every stored operation whose 120 s are over or whose start is later
// than now, and completes every recorded exit at once, so that a guest does not
// stay blocked until somebody sends the same request again. The broker process calls it
// at its start and regularly after it (docs/spec/Fence-store.md, "When an operation
// ends"). It sends no stop and revokes nothing.
//
// An operation whose exit nobody recorded ends UNKNOWN, whatever plan is configured. One
// with a recorded exit is completed as by its own request. That needs its plan for the
// look; without it, it stays open, and after a refusal it does until 120 s after its start or that of this broker process, whichever is later. An operation whose state never landed gets one, and
// with it its 120 s. The error names each operation that it could not end; the others
// are ended all the same.
func (b *Broker) EndExpired(ctx context.Context) error {
	return b.endOpen(ctx, func(stored) bool { return true })
}

// EndExpiredOf is EndExpired for the operations of one guest. It touches no operation of another one, so a caller that
// knows of a recorded exit whose proof cannot be made now can leave that one alone.
func (b *Broker) EndExpiredOf(ctx context.Context, vm record.UUID) error {
	return b.endOpen(ctx, func(op stored) bool { return op.req.Target.VM == vm })
}

func (b *Broker) endOpen(ctx context.Context, which func(stored) bool) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	ops, err := readOperations(b.cfg.Store)
	if err != nil {
		return err
	}
	var failed error
	for _, op := range ops {
		if !op.open || !which(op) {
			continue
		}
		if err := b.endExpired(ctx, op); err != nil {
			failed = errors.Join(failed, fmt.Errorf("operation %x: %w", op.digest[:8], err))
		}
	}
	return failed
}

func (b *Broker) endExpired(ctx context.Context, op stored) error {
	if _, err := b.checkStore(op.req.Target.VM); err != nil {
		return b.met(op.req.Target.VM, err)
	}
	st, err := b.loadState(op.digest)
	if err != nil {
		return err
	}
	if st.Step != StepObserved { // a recorded exit waits for nothing: its authorization may run out
		if !b.over(st) {
			return nil
		}
		_, err := b.end(op.req, st)
		return err
	}
	pt, err := b.bind(op.req)
	if err != nil {
		return err
	}
	raw, err := b.cfg.Store.Get(requestPath(op.digest))
	if err != nil {
		return err
	}
	_, err = b.sign(ctx, raw, op.req, pt, st)
	return err
}
