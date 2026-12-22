package promise

import (
	"errors"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/vfs"
)

// A promise that arrives while WhileOpen runs is decided after it, and from
// then on WhileOpen refuses the closed authority without running anything.
func TestWhileOpenIsOrderedAgainstAPromise(t *testing.T) {
	v := id(0x21)
	s := openReady(t, newSim(t, vfs.Lose, 1), noGrants(), v)
	auth := authority(1, v)
	entered, leave, promised := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	ran := make(chan error, 1)
	go func() {
		ran <- s.WhileOpen(auth, func() error {
			close(entered)
			<-leave
			return s.Closed(auth) // still open: the promise waits
		})
	}()
	<-entered
	go func() {
		r, err := s.Promise(t.Context(), auth, promiseFor(t, auth, 1, 2, 2, 1), noGrants())
		if err == nil && r.Outcome != Accepted {
			err = errors.New(r.Outcome.String())
		}
		promised <- err
	}()
	select {
	case err := <-promised:
		t.Fatalf("a promise was decided while fn ran: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	close(leave)
	if err := errors.Join(<-ran, <-promised); err != nil {
		t.Fatal(err)
	}
	if err := s.WhileOpen(auth, func() error { t.Error("ran under a closed authority"); return nil }); !errors.Is(err, ErrClosed) {
		t.Fatalf("after the promise: %v", err)
	}
	failed := errors.New("fn failed")
	if err := s.WhileOpen(authority(2, v), func() error { return failed }); !errors.Is(err, failed) {
		t.Fatalf("fn's error: %v", err)
	}
}
