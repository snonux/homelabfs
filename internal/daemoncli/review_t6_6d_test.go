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

// Finding 42, its part of the client, cured by C45 and turned round: an ask waits for no read of
// others. One read hangs (a stranger's, or that of the startup floor), another fails and gets a new
// client at once; an ask that comes then has its own answer in its own time.
func TestReviewT66dAnAskWaitsForNoOtherRead(t *testing.T) {
	slow := &slowGrants{&scriptedGrants{t: t, err: coord.ErrUnavailable}, make(chan struct{}), make(chan struct{})}
	opens := 0
	g := &reopeningGrants{client: slow, open: func() (grantClient, error) { opens++; return &scriptedGrants{t: t, err: coord.ErrUnavailable}, nil }}
	hung := make(chan struct{})
	go func() { defer close(hung); _, _ = g.GetGrant(t.Context(), uuidN(1)) }()
	<-slow.inside
	for id := byte(2); id < 5; id++ {
		done := make(chan error, 1)
		go func() { _, err := g.GetAttempt(t.Context(), uuidN(id)); done <- err }()
		select {
		case err := <-done:
			if !errors.Is(err, coord.ErrUnavailable) {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("a read waits for that of another")
		}
	}
	if slow.closed.Load() {
		t.Error("closed under a read")
	}
	close(slow.leave)
	<-hung
	if opens != 3 { // the hung read fails too, but its client was replaced long ago
		t.Errorf("%d openings", opens)
	}
	if !slow.closed.Load() {
		t.Error("the last read did not close the old client")
	}
	if err := g.Close(); err != nil {
		t.Fatal(err)
	}
}
