package fsservice

import (
	"errors"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// A caller that has seen a request's completion must find the service done
// with it: s.accepted may not still hold the request (j55). Otherwise a
// quiescence check such as CheckPrivateControlNamespace answers a spurious
// BUSY right after the caller's last reply. The test holds s.mu in short
// spells; whenever it sees the completion while holding s.mu, the request
// must already be gone from s.accepted.
func TestCompletionVisibleOnlyAfterRequestLeavesAccepted(t *testing.T) {
	f := setup(t, "sim")
	f.start()
	s := f.service
	c := fsapi.Command{Operation: fsapi.Lookup, Mount: f.c.Storage.Volume, Parent: f.c.Storage.Root, Name: "absent"}
	for i := 0; i < 20; i++ {
		r := fsapi.NewRequest(fsapi.Cred{UID: 1000, GID: 1001})
		if err := s.Dispatch(t.Context(), r, c); err != nil {
			t.Fatal(err)
		}
		for done := false; !done; {
			s.mu.Lock()
			time.Sleep(200 * time.Microsecond) // let the worker reach finish while held
			select {
			case <-r.Completion().Done():
				done = true
				if s.accepted[r] {
					s.mu.Unlock()
					t.Fatal("completion published while the request is still accepted")
				}
			default:
			}
			s.mu.Unlock()
			if err := t.Context().Err(); err != nil {
				t.Fatal(err)
			}
		}
		// Negative: a completed request is never admitted again.
		if err := s.Dispatch(t.Context(), r, c); !errors.Is(err, fsapi.Stale) {
			t.Fatal("redispatch of a completed request", err)
		}
	}
	if err := s.CheckPrivateControlNamespace(t.Context()); err != nil {
		t.Fatal(err)
	}
}
