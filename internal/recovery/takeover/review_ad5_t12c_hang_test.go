package takeover

import (
	"context"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// H3. The look of C3 reads the join records and the floors of this node, under the locks of their stores. Beside a disk that hangs
// it does not come back, and it has not the minute that every other look has: neither the command nor the turn of it ends.
func TestReviewT12cTheLookOfC3HasTheTimeOfALook(t *testing.T) {
	w, _ := fenced(t)
	free := make(chan struct{})
	w.close.Exclusion.Look = func(context.Context, record.NormalAuthority, [2]record.Launch) error { <-free; return nil }
	s := w.atC()
	s.clock.round = 20 * time.Millisecond
	said := make(chan error, 1)
	go func() { _, err := s.Start(t.Context(), w.command()); said <- err }()
	select {
	case err := <-said:
		if !slices.Equal(names(err), []string{BlockDiscovery}) {
			t.Error(err)
		}
		close(free)
	case <-time.After(5 * time.Second):
		t.Error("takeover-start does not come back")
		close(free)
		if err := <-said; err != nil {
			t.Log(err)
		}
	}
}
