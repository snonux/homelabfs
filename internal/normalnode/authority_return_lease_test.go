package normalnode

import (
	"context"
	"errors"
	"testing"
	"time"
)

// A step of a node that comes back does not fail because a checkpoint is being written: it
// interrupts that pass, and waits for its end.
func TestReturnInterruptsAPass(t *testing.T) {
	var l authorityLease
	pass, release, err := l.take(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		<-pass.Done()
		time.Sleep(10 * time.Millisecond) // the pass ends its write
		release()
	}()
	held, done, err := l.takeOver(t.Context())
	if err != nil || !l.owns(held) || !errors.Is(context.Cause(pass), errReturning) || !errors.Is(errReturning, errAuthorityChange) {
		t.Fatalf("%v, cause %v", err, context.Cause(pass))
	}
	if _, _, err := l.take(t.Context()); !errors.Is(err, errAuthorityLeased) {
		t.Fatalf("a pass beside the return: %v", err)
	}
	short, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	if _, _, err := l.takeOver(short); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a pass that does not end: %v", err)
	}
	done()
	if _, done, err := l.takeOver(t.Context()); err != nil {
		t.Fatal(err)
	} else {
		done()
	}
}
