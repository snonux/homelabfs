package daemoncli

// Delivery between the nodes on the replication serve path (task gb5;
// docs/spec/Checkpoints-W3-daemon-wiring.md), off by default:
// all_origin_retention turns it on. This node then writes rolling journals,
// keeps copies of every other node's streams, sends its own, and opens
// sessions with every node instead of only the one it depends on. It unlinks
// nothing: that needs a lease holder, which this daemon does not have
// (serveOptions.retention). Only with all_origin_transactions it trims, below the starts
// that all nodes agree on (withTrim).

import (
	"context"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/transport"
)

// Connection limits. A session with every node takes four connections a peer
// (control, live and bulk each way) instead of two, and while a session is
// replaced the old ones still count. 32 is what the transport's 128 MiB bound
// allows at 4 MiB each.
const (
	connectionsDefault = 16
	connectionsCatchUp = 32
)

func serveConnections(c Config) int {
	if c.AllOriginRetention {
		return connectionsCatchUp
	}
	return connectionsDefault
}

// startCatchUp starts the service; without the key it returns nil and builds
// nothing. Ordered restart keeps the rolling journals but reserves
// their copies for inspection, even while waiting for exclusion. A lab mount's C has none, and
// sends its journal again once it is back.
func (s *replicationServe) startCatchUp(c Config) (*normalnode.CatchUp, error) {
	if !c.AllOriginRetention || s.opts.orderLaunches && s.opts.restart && !s.returnsAbove() {
		return nil, nil
	}
	dial := s.dialBulk
	if bulk := s.opts.bulk; bulk != nil {
		dial = func(ctx context.Context, peer fsapi.UUID) (*transport.Conn, error) {
			return bulk(ctx, peer, s.dialBulk)
		}
	}
	o := normalnode.CatchUpOptions{Dial: dial, Interval: s.opts.tick, Report: s.report, Retention: s.opts.retention, Space: s.journal.Space, Returns: s.returnsAbove()}
	s.withTrim(c, &o)
	if s.opts.restart {
		s.returned = make(chan struct{})
		o.After = s.returned
	}
	return s.node.StartCatchUp(o)
}

// dialBulk opens a bulk connection to peer on their current session.
func (s *replicationServe) dialBulk(ctx context.Context, peer fsapi.UUID) (*transport.Conn, error) {
	addr, err := s.peerAddress(peer)
	if err != nil {
		return nil, err
	}
	return s.node.Transport().Dial(ctx, peer, addr, transport.Bulk)
}

// grantSource is the promise floor's grant read.
func (s *replicationServe) grantSource() promise.GrantReader {
	if s.opts.grants != nil {
		return s.opts.grants
	}
	if s.reopening != nil {
		return s.reopening
	}
	return grantReader(s.grants)
}
