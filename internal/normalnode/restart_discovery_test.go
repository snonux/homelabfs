package normalnode

import (
	"context"
	"encoding/hex"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

type discoveryPeer struct {
	fakeRestart
	reader       *restartActivations
	answer       recovery.Discovered
	scans, calls int
	afterScan    error
}

func (p *discoveryPeer) Scan(_ context.Context, s record.OriginStream) (recovery.Scan, error) {
	p.scans++
	p.reader.err = p.afterScan
	return recovery.Scan{Stream: s}, nil
}

func (p *discoveryPeer) Discover(context.Context) (recovery.Discovered, error) {
	p.calls++
	return p.answer, nil
}

func orderedDiscovery(t *testing.T, a record.NormalAuthority, n *Node) (*discoveryPeer, RestartConfig) {
	t.Helper()
	h, err := record.NormalAuthorityHash(a)
	if err != nil {
		t.Fatal(err)
	}
	r := hintReader(a)
	r.err = coord.ErrUnavailable
	r.record.Activation.Sequencer = coord.Launch(a.Sequencer)
	r.record.Activation.Partner = coord.Launch(a.OwnerPartner)
	r.record.Activation.Authority = hex.EncodeToString(h[:])
	peer := &discoveryPeer{reader: r, answer: recovery.Discovered{Authority: a, Reachable: true, Continuous: true,
		Pointer: &recovery.Pointer{Authority: h, Sequencer: a.Sequencer.Node, Partner: a.OwnerPartner.Node}}}
	peer.streams = restartStreams(a)
	c := peer.config()
	c.Previous, c.Excluder = n.PreviousLaunch, restartProof{a.Sequencer}
	c.RecordExclusion, c.ListAfterExclusion, c.Store = true, true, nil
	c.Disk, c.Discovery, c.Activations = peer, peer, r
	// This peer supplies already durable, in-memory inventories.
	c.SyncReports = func(ctx context.Context, expected []recovery.ReportPrefix) error {
		if len(expected) != len(peer.streams) {
			return errors.New("unexpected number of inspected journals")
		}
		return ctx.Err()
	}
	return peer, c
}

// A peer can echo the exact installed bytes and an apparently matching
// pointer, even when the coordination client cannot read one.
func TestRestartDiscoveryNeedsCoordination(t *testing.T) {
	a := restartAuthority()
	n := proofNode(t, a)
	peer, c := orderedDiscovery(t, a, n)
	peer.afterScan = coord.ErrUnavailable
	s, err := n.RunRestart(t.Context(), c)
	if err != nil || s.Reason != recovery.ReasonCoordination || s.Hold != recovery.Waiting || !heldAtDiscovery(n, s) || peer.calls != 0 || peer.scans != 1 || len(peer.reader.seen) != 2 {
		t.Fatalf("unavailable coordination: %+v %v, %d peer calls, %d scans, %d activation reads", s, err, peer.calls, peer.scans, len(peer.reader.seen))
	}
}

func TestRestartDiscoveryChecksPointer(t *testing.T) {
	for _, test := range []struct {
		name         string
		setup        func(*discoveryPeer)
		reads, calls int
		wantErr      error
		reason       string
	}{
		{"retry", func(p *discoveryPeer) { p.answer.Pointer = nil; p.answer.Continuous = false }, 2, 1, nil, recovery.ReasonSequencer},
		{"known", func(p *discoveryPeer) { p.reader.err = nil; p.afterScan = coord.ErrDenied; p.answer.Continuous = false }, 1, 1, nil, recovery.ReasonSequencer},
		{"denied", func(p *discoveryPeer) { p.afterScan = coord.ErrDenied }, 2, 0, coord.ErrDenied, ""},
		{"another", func(p *discoveryPeer) {
			p.reader.record.Activation.Authority = hintReader(p.answer.Authority).record.Activation.Authority
		}, 2, 1, nil, recovery.ReasonCoordination},
	} {
		t.Run(test.name, func(t *testing.T) {
			a := restartAuthority()
			n := proofNode(t, a)
			p, c := orderedDiscovery(t, a, n)
			test.setup(p)
			s, err := n.RunRestart(t.Context(), c)
			if !errors.Is(err, test.wantErr) || !heldAtDiscovery(n, s) || len(p.reader.seen) != test.reads || p.calls != test.calls || p.scans != 1 || test.reason != "" && (s.Reason != test.reason || s.Hold != recovery.Waiting) {
				t.Fatalf("status %+v err %v peer %d scans %d reads %d", s, err, p.calls, p.scans, len(p.reader.seen))
			}
		})
	}
}

// A verified local inventory admits recovery traffic only.
func heldAtDiscovery(n *Node, s recovery.Status) bool {
	_, h, _ := n.Replication().InstalledAuthority()
	return s.Phase == recovery.Discovering && s.RecoveryReady && !s.Readiness().ServingReady &&
		!n.Readiness().ServingReady(s.Closure, h) && errors.Is(n.Replication().Ready(), ErrNotReady)
}
