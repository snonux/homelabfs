package daemoncli

import (
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// A rename that fits, whose client asks again each three seconds, beside a client that writes one byte ten times a second. Starts come for the receipts
// of that one too, so more than one went by when the rename is asked again.
func TestReview9hARenameAskedAgainSlowly(t *testing.T) {
	s, file := nearlyFull9g(t, 3)
	stop, done := make(chan struct{}), make(chan int, 1)
	go func() {
		n := 0
		for {
			select {
			case <-stop:
				done <- n
				return
			case <-time.After(100 * time.Millisecond):
			}
			if _, err := s.call(1, clientRoot, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte("y")}); err == nil {
				n++
			}
		}
	}()
	time.Sleep(2 * time.Second)
	s.number++
	q, began, asked := s.request(s.number, "f1", "g1"), time.Now(), 0
	var out fsapi.TransactionOutcome
	for time.Since(began) < 40*time.Second {
		asked++
		if out = waitFor(s, s.service().Execute(q)); out.Claimed || out.Code != fsapi.AuthorityUnavailable {
			break
		}
		time.Sleep(3 * time.Second)
	}
	close(stop)
	t.Logf("asked %d times in %v: %v %v; %d writes went", asked, time.Since(began), out.State, out.Code, <-done)
	if out.State != fsapi.Committed {
		t.Errorf("a rename that fits: %v %v", out.State, out.Code)
	}
	s.stop()
}
