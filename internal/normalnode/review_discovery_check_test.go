package normalnode

import (
	"context"
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

// The first unavailable read occurs at startup. During discovery both
// members return a good vector, but from two transactions.
func TestReviewDiscoveryMixedRetry(t *testing.T) {
	a := restartAuthority()
	second := a.Volumes[0]
	second.Volume = id(82)
	a.Volumes = append(a.Volumes, second)
	n := proofNode(t, a)
	p, c := orderedDiscovery(t, a, n)
	p.reader.change = func(r *coord.ActivationRecord) {
		if r.Activation.Volume == second.Volume {
			r.Revision++
		}
	}
	s, err := n.RunRestart(t.Context(), c)
	first := a.Volumes[0].Volume
	if err == nil || !heldAtDiscovery(n, s) || p.calls != 0 || p.scans != 1 || !slices.Equal(p.reader.seen, []record.UUID{first, first, second.Volume}) {
		t.Fatalf("status %+v err %v peer %d scans %d reads %v", s, err, p.calls, p.scans, p.reader.seen)
	}
}

type reviewCancelledPeer struct {
	peer   *discoveryPeer
	cancel context.CancelFunc
}

func (p reviewCancelledPeer) Discover(ctx context.Context) (recovery.Discovered, error) {
	result, err := p.peer.Discover(ctx)
	p.cancel()
	return result, err
}

func TestReviewDiscoveryLostContext(t *testing.T) {
	a := restartAuthority()
	n := proofNode(t, a)
	p, c := orderedDiscovery(t, a, n)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c.Discovery = reviewCancelledPeer{p, cancel}
	s, err := n.RunRestart(ctx, c)
	if !errors.Is(err, context.Canceled) || !heldAtDiscovery(n, s) || p.calls != 1 || len(p.reader.seen) != 2 {
		t.Fatalf("cancelled after peer answer: %+v %v, calls %d reads %v", s, err, p.calls, p.reader.seen)
	}
}

// An unavailable activation cannot make a missing discovery collaborator
// appear usable. Configuration must fail before reading any old journals.
func TestReviewDiscoveryRequiresPeer(t *testing.T) {
	a := restartAuthority()
	n := proofNode(t, a)
	p, c := orderedDiscovery(t, a, n)
	c.Discovery = nil
	s, err := n.RunRestart(t.Context(), c)
	if err == nil || s.RecoveryReady || p.calls != 0 || p.scans != 0 || len(p.reader.seen) != 1 {
		t.Fatalf("no peer: %+v %v, calls %d scans %d reads %v", s, err, p.calls, p.scans, p.reader.seen)
	}
}
