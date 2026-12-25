// Package ctxlock takes a lock that somebody else may hold over a call to the disk, and gives the
// wait up with a context. An answer to a takeover has an end and such a call has none
// (docs/spec/Takeover/16-the-steps-at-a-serving-node.md, "An ask and its time").
package ctxlock

import (
	"context"
	"time"
)

// Tryer is a *sync.Mutex, or a *sync.RWMutex for writing.
type Tryer interface{ TryLock() bool }

const pause = 5 * time.Millisecond

// Lock takes l, or returns the error of ctx if that ends first. A lock that is free is taken also
// after the end of ctx: whoever waits for nobody finds everything as with l.Lock.
func Lock(ctx context.Context, l Tryer) error {
	for !l.TryLock() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pause):
		}
	}
	return nil
}
