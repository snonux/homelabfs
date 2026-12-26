package daemoncli

import (
	"context"
	"errors"
	"fmt"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/normalnode"
)

// errAsksHang: a takeover session was still being served a whole ask after its end.
var errAsksHang = errors.New("takeover sessions do not end")

// serveAsks reads the asks of the takeover sessions (6j-3) and returns what ends that: it lets no session in,
// ends those that are served and waits until none is left, but no longer than the time of one ask. run calls it
// after the end of the door and before anything is closed. The end of the daemon's own ctx does not end them:
// an ask that runs then is told so by the door. Without all_origin_takeover it starts nothing.
func (s *replicationServe) serveAsks(ctx context.Context) (end func() error) {
	if s.security == nil {
		return func() error { return nil }
	}
	ctx, stop := context.WithCancel(context.WithoutCancel(ctx))
	over := make(chan struct{})
	go func() {
		defer close(over)
		err := s.node.ServeTakeovers(ctx, s.log, normalnode.TakeoverHooks{Events: s.security.record,
			Ended: func(peer fsapi.UUID, err error) { s.report("takeover session", peer, err) }})
		if err != nil {
			s.report("takeover sessions", fsapi.UUID{}, err)
		}
	}()
	return func() error {
		stop()
		t := time.NewTimer(s.opts.timeout * 2 / 3)
		defer t.Stop()
		select {
		case <-over:
			return nil
		case <-t.C:
			return fmt.Errorf("%w: nothing is closed", errAsksHang)
		}
	}
}
