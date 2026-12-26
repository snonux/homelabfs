package hostreg

import (
	"context"
	"errors"
	"fmt"
	"time"

	"git.buetow.org/homelabfs/internal/emergency/registry"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

var (
	// ErrEmergency: the registry on the disk says that an emergency is active.
	ErrEmergency = errors.New("hostreg: an emergency is active")
	// ErrChanged: the registry is normal, but not the record that this process began with. An emergency may
	// have come and gone since. Only a new start judges that anew.
	ErrChanged = errors.New("hostreg: the emergency registry has changed since the start of this process")
	// ErrSlowLook: the disk did not say in time what the registry is.
	ErrSlowLook = errors.New("hostreg: the emergency registry was not read in time")
)

// StillNormal returns a function that is nil only if the registry on the disk says now that no emergency is
// active, by the very record that in was opened with. in itself keeps that record in RAM, and another process
// writes the next one. Each call reads the disk from its own beginning on and remembers nothing; what is
// pending or cannot be read is an error. A call takes no longer than wait: beside a disk that hangs one read
// stays behind, on handles of its own, and the calls after it wait for that one and begin none.
func (in *Installed) StillNormal(wait time.Duration) func() error {
	_, began, err := in.Registry.Current()
	l := &looks{wait: wait, free: make(chan struct{}, 1)}
	l.look = func(ctx context.Context) error {
		if err != nil {
			return fmt.Errorf("%w: at the start it was not readable: %w", ErrChanged, err)
		}
		return lookAgain(ctx, in.Binding, began)
	}
	return l.now
}

// looks has one look at a time.
type looks struct {
	wait time.Duration
	free chan struct{} // holds a token while a look runs
	look func(context.Context) error
}

func (l *looks) now() error {
	ctx, stop := context.WithTimeout(context.Background(), l.wait)
	defer stop()
	select {
	case l.free <- struct{}{}:
	case <-ctx.Done():
		return fmt.Errorf("%w: a look of before does not end", ErrSlowLook)
	}
	said := make(chan error, 1)
	go func() {
		err := l.look(ctx)
		<-l.free
		said <- err
	}()
	select {
	case err := <-said:
		return err
	case <-ctx.Done():
		return ErrSlowLook
	}
}

func lookAgain(ctx context.Context, b Binding, began em.ObjectRef) error {
	in, err := Open(ctx, b, nil)
	if err != nil {
		return err
	}
	c, ref, err := in.Registry.Current()
	if err = errors.Join(err, in.Close()); err != nil {
		return err
	}
	switch {
	case registry.Active(c.Phase):
		return fmt.Errorf("%w: phase %d, revision %d", ErrEmergency, c.Phase, c.Revision)
	case ref != began:
		return fmt.Errorf("%w: revision %d", ErrChanged, c.Revision)
	}
	return nil
}
