package daemoncli

// Independent review of T6 slice 6d: the reads of who may ask through the client of the grants. A
// test with "Shows" in its name passes while its finding is open. See REVIEW-ad5-t6-2.md.

import (
	"context"
	"errors"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
)

// slowGrants answers a read of the volume 1 only once it is let go, and all others with "away".
type slowGrants struct {
	*scriptedGrants
	inside, leave chan struct{}
}

func (g *slowGrants) GetGrant(context.Context, fsapi.UUID) (coord.Allocation, error) {
	close(g.inside)
	<-g.leave
	return coord.Allocation{}, coord.ErrUnavailable
}

// Finding 42: an ask waits for the reads of others, whatever its own time is. One read hangs (a
// stranger's, or that of the startup floor), another fails and wants a new client; from then on
// nobody gets in, and the context of the ask is not looked at.
func TestReviewT66dShowsAnAskOutlivesItsTime(t *testing.T) {
	slow := &slowGrants{&scriptedGrants{t: t, err: coord.ErrUnavailable}, make(chan struct{}), make(chan struct{})}
	g := &reopeningGrants{client: slow, open: func() (grantClient, error) { return &scriptedGrants{t: t, err: coord.ErrUnavailable}, nil }}
	hung, failed, asked := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() { defer close(hung); _, _ = g.GetGrant(t.Context(), uuidN(1)) }()
	<-slow.inside
	go func() { defer close(failed); _, _ = g.GetAttempt(t.Context(), uuidN(2)) }()
	time.Sleep(50 * time.Millisecond) // it waits for the lock now
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	go func() { _, err := g.GetAttempt(ctx, uuidN(3)); asked <- err }()
	select {
	case err := <-asked:
		t.Errorf("CURED? %v", err)
	case <-time.After(500 * time.Millisecond):
		if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			t.Error("its time is not over")
		}
	}
	close(slow.leave)
	<-hung
	<-failed
	if err := <-asked; !errors.Is(err, coord.ErrUnavailable) { // its own turn came at last, and etcd was away
		t.Errorf("the late answer: %v", err)
	}
	if err := g.Close(); err != nil {
		t.Fatal(err)
	}
}
