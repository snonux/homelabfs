package takeover

// One look at a time, and one minute for it (docs/spec/Takeover/13-building-the-messages.md, "9c. What a
// node says"). A disk that hangs does not hear the end of a context, and every look beside it would hold its
// memory for as long.

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

const (
	lookTime = time.Minute
	// lookEnds is for a look that hears the end of its context, so that it is not taken for one that hangs.
	lookEnds = 100 * time.Millisecond
)

var errLookRuns = errors.New("a look still runs, and none is started beside it")

// oneLook has the looks that run: one for each node that is asked.
type oneLook[T any] struct {
	clock transport.Clock
	look  func(context.Context, record.UUID) (T, error)

	mu   sync.Mutex
	runs map[record.UUID]time.Time // since when
}

type looked[T any] struct {
	got T
	err error
}

// at looks at a node, and returns when the time is over, also if the look does not.
func (o *oneLook[T]) at(ctx context.Context, node record.UUID) (T, error) {
	var none T
	if err := o.begin(node); err != nil {
		return none, err
	}
	limited, cancel := o.clock.WithTimeout(ctx, lookTime)
	done := make(chan looked[T], 1)
	go func() {
		defer cancel()
		got, err := o.look(limited, node)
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
		return fmt.Errorf("%w; it began %v ago", errLookRuns, o.clock.Now().Sub(since).Round(time.Second))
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

// bounded puts the two looks of c under their time, and what a node says under its limits.
func (c Config) bounded() Config {
	facts, emergency := c.Facts, c.Emergency
	nodes := &oneLook[Facts]{clock: c.Clock, look: func(ctx context.Context, n record.UUID) (Facts, error) {
		f, err := facts(ctx, n)
		return f.bounded(), err
	}}
	c.Facts = nodes.at
	here := &oneLook[struct{}]{clock: c.Clock, look: func(ctx context.Context, _ record.UUID) (struct{}, error) { return struct{}{}, emergency(ctx) }}
	c.Emergency = func(ctx context.Context) error {
		_, err := here.at(ctx, record.UUID{})
		if errors.Is(err, errLookRuns) || errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("%w: %w", ErrEmergencyUnknown, err)
		}
		return err
	}
	return c
}
