//go:build linux

package daemoncli

// Attacks of the review of the last part of T12 (docs/reviews/REVIEW-ad5-t12.md, "The third part").

import (
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// H2. A client of C sets the access time of the root while the successor makes its first write, and is told that it is done. The
// first write has the time from before the takeover, and comes behind it: the write that the client was told of is gone.
func TestReviewT12cTheFirstWriteHidesNoWriteOfAClient(t *testing.T) {
	p := newServeProof(t)
	x := p.toI4()
	want := fsapi.Timestamp{Seconds: 1234567890, Nanoseconds: 5}
	stop := make(chan struct{})
	var all sync.WaitGroup
	for range 4 { // a client that tries again as long as it is told that nobody serves
		all.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				r, err := p.call(2, clientRoot, fsapi.Command{Operation: fsapi.Setattr, Object: p.root(2), Attributes: fsapi.Attributes{Atime: &want}})
				if err == nil && r.Code == fsapi.OK {
					return
				}
			}
		})
	}
	x.serves(2)
	x.serves(1)
	all.Wait() // each client has its OK
	close(stop)
	time.Sleep(2 * time.Second) // for what C still has in its queue
	if got := p.must(2, fsapi.Command{Operation: fsapi.Getattr, Object: p.root(2)}).Attr.Atime; got != want {
		t.Errorf("four calls were told OK for the access time %+v, nobody else writes, and it is %+v", want, got)
	}
}
