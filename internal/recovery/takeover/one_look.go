package takeover

// One look at a time, and one minute for it (docs/spec/Takeover/18-building-the-controller.md, "9c. What a
// node says"). A disk that hangs does not hear the end of a context, and every look beside it would hold its
// memory for as long.

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/transport"
)

const (
	lookTime = time.Minute
	// lookEnds is for a look that hears the end of its context, so that it is not taken for one that hangs.
	lookEnds = 100 * time.Millisecond
)

// oneLook has the looks that run: one for each node that is asked, or for each volume.
type oneLook[T any] struct {
	clock transport.Clock

	mu   sync.Mutex
	runs map[record.UUID]time.Time // since when
}

type looked[T any] struct {
	got T
	err error
}

// at looks at a node, and returns when the time is over, also if look does not.
func (o *oneLook[T]) at(ctx context.Context, node record.UUID, look func(context.Context) (T, error)) (T, error) {
	var none T
	if err := o.begin(node); err != nil {
		return none, err
	}
	limited, cancel := o.clock.WithTimeout(ctx, lookTime)
	done := make(chan looked[T], 1)
	go func() {
		defer cancel()
		got, err := look(limited)
		o.end(node)
		done <- looked[T]{got, err}
	}()
	select {
	case l := <-done:
		return l.got, l.err
	case <-limited.Done():
	}
	select {
	case l := <-done:
		return l.got, l.err
	case <-time.After(lookEnds):
	}
	if err := ctx.Err(); err != nil {
		return none, err
	}
	return none, fmt.Errorf("the look was not finished in its time, and it still runs: %w", limited.Err())
}

func (o *oneLook[T]) begin(node record.UUID) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if since, ok := o.runs[node]; ok {
		return fmt.Errorf("%w; it began %v ago", ErrLookRuns, o.clock.Now().Sub(since).Round(time.Second))
	}
	if o.runs == nil {
		o.runs = map[record.UUID]time.Time{}
	}
	o.runs[node] = o.clock.Now()
	return nil
}

func (o *oneLook[T]) end(node record.UUID) {
	o.mu.Lock()
	defer o.mu.Unlock()
	delete(o.runs, node)
}

// bounded puts every look of c under its time, and what a node says under its limits.
func (c Config) bounded() Config {
	facts, emergency := c.Facts, c.Emergency
	nodes, here := &oneLook[Facts]{clock: c.Clock}, &oneLook[struct{}]{clock: c.Clock}
	c.Facts = func(ctx context.Context, n record.UUID) (Facts, error) {
		return nodes.at(ctx, n, func(ctx context.Context) (Facts, error) {
			f, err := facts(ctx, n)
			return f.bounded(), err
		})
	}
	c.Emergency = func(ctx context.Context) error {
		_, err := here.at(ctx, record.UUID{}, func(ctx context.Context) (struct{}, error) { return struct{}{}, emergency(ctx) })
		if errors.Is(err, ErrLookRuns) || errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("%w: %w", ErrEmergencyUnknown, err)
		}
		return err
	}
	c.Close = c.Close.bounded(c.Clock)
	return c
}

// bounded: the last selected slot is read from a copy on the disk of this node, which can hang as in any other look. So can the join
// records and the floors that the look of C3 reads.
func (c *CloseConfig) bounded(clock transport.Clock) *CloseConfig {
	if c == nil {
		return nil
	}
	type slot struct {
		ref record.NormalRef
		ok  bool
	}
	out, volumes := *c, &oneLook[slot]{clock: clock}
	out.Selected = func(ctx context.Context, a record.NormalAuthority, v, lost record.UUID) (record.NormalRef, bool, error) {
		got, err := volumes.at(ctx, v, func(ctx context.Context) (slot, error) {
			ref, ok, err := c.Selected(ctx, a, v, lost)
			return slot{ref, ok}, err
		})
		return got.ref, got.ok, err
	}
	out.Exclusion = c.Exclusion.bounded(clock)
	return &out
}

func (e *Exclusion) bounded(clock transport.Clock) *Exclusion {
	if e == nil || e.Look == nil {
		return e
	}
	out, looks, domains := *e, &oneLook[struct{}]{clock: clock}, &oneLook[[]fence.Domain]{clock: clock}
	out.Domains = func(ctx context.Context, a record.NormalAuthority, pair [2]record.Launch) ([]fence.Domain, error) {
		return domains.at(ctx, a.Closure, func(ctx context.Context) ([]fence.Domain, error) { return e.Domains(ctx, a, pair) })
	}
	out.Look = func(ctx context.Context, a record.NormalAuthority, pair [2]record.Launch) error {
		_, err := looks.at(ctx, a.Closure, func(ctx context.Context) (struct{}, error) { return struct{}{}, e.Look(ctx, a, pair) })
		return unfinished(err)
	}
	return &out
}

// unfinished makes a wait of a look of C3 that did not come to its end: it is no word that C3 cannot.
func unfinished(err error) error {
	if WaitReason(err) == "" && (errors.Is(err, ErrLookRuns) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)) {
		return WaitFor("discovery", err)
	}
	return err
}
