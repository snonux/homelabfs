package normalnode

// The takeover sessions of a node (T6 slice 6j, task ad5; docs/spec/Takeover/13-building-the-messages.md, "What
// 6j does with the sessions").

import (
	"context"
	"log/slog"
	"sync"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/secevent"
	"git.buetow.org/homelabfs/internal/transport"
)

// TakeoverHooks hear of what a peer did on a takeover session. Both may be nil.
type TakeoverHooks struct {
	Events secevent.Hook
	// Ended is told of each session that ended: nil if that was the peer's or the transport's doing.
	Ended func(peer fsapi.UUID, err error)
}

// ServeTakeovers answers the asks on every takeover session that a peer opens, until ctx ends or the endpoint
// closes. Then it ends the sessions and returns once each has been served to its end, so after it nothing of
// them is at the node any more. Whoever ends the node calls EndSteps first, then ends ctx and waits, and only
// then closes the node (C85). It serves the sessions of this node's own transport and no others: that keeps one
// for each peer that dialled, and nothing else here bounds their number. Without takeover it does nothing.
func (n *Node) ServeTakeovers(ctx context.Context, log *slog.Logger, h TakeoverHooks) error {
	if n.takeover == nil {
		return nil
	}
	sessions, err := participant.NewSessions(n.takeover.door, log, h.Events)
	if err != nil {
		return err
	}
	sessions.Tell(n.tellFacts)
	sessions.Reports(n.answerReport)
	ctx, end := context.WithCancel(ctx)
	var all sync.WaitGroup
	defer all.Wait()
	defer end() // before the wait: the endpoint may have closed while ctx goes on
	for {
		s, err := n.endpoint.AcceptTakeover(ctx)
		if err != nil {
			return nil // ctx ended or the endpoint closed; nothing else ends it
		}
		all.Go(func() {
			err := sessions.Serve(ctx, n.takeoverEnds(s), s)
			if ctx.Err() == nil && h.Ended != nil {
				h.Ended(s.Info().Peer, err)
			}
		})
	}
}

func (n *Node) takeoverEnds(s *transport.TakeoverSession) participant.Ends {
	i, id := s.Info(), n.lifetime.Identity()
	return participant.Ends{Cluster: id.Cluster, Session: i.Session, Self: record.Launch{Node: id.Node, Incarnation: id.Incarnation}, Peer: record.Launch{Node: i.Peer, Incarnation: i.Incarnation}}
}
