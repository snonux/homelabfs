package normalnode

// The takeover sessions of a node (T6 slice 6j, task ad5; docs/spec/Takeover/13-building-the-messages.md, "What
// 6j does with the sessions").

import (
	"context"
	"errors"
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
	sessions.Fences(n.tellFence)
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

// ErrServeNotBuilt is the answer to the ask of V1 at a node without a SuccessorServer. The attempt then waits for good
// (WAITING(serve-not-built)), and nobody serves.
var ErrServeNotBuilt = errors.New("normalnode: this node has nothing that serves a successor authority")

// ActivatedSuccessor is what V1 asks this node to serve. When it is handed over, the node has checked all of it against its own
// disk: the recovery, the manifest and the stored authority are of this attempt, and the activation is kept here, synced.
type ActivatedSuccessor struct {
	Attempt   record.UUID
	Authority record.NormalAuthority
	Hash      record.Hash // of Authority
	// Predecessor is the authority that ended, whose survey the view is made of.
	Predecessor record.Hash
	Activation  record.SeenActivation
	Recovery    record.NormalRef // the NormalRecovery in the journal of this node
	Manifest    record.NormalRef // the TransitionManifest there
	Survey      record.Hash      // the digest of S5
	View        record.Hash      // nextview.View.Digest of the view that both nodes made at M4
	Through     uint64           // the last slot of the predecessor that the view has
}

// Served is what a node serves. Its launch is the one that answers.
type Served struct {
	Authority record.Hash
	Launch    record.Launch
	Last      uint64      // the last slot of the predecessor that the view has (Through)
	View      record.Hash // of the view that the roles began with
}

// SuccessorServer makes the roles of this node serve a successor (V1). It is asked at C, the next partner, before B, the next
// sequencer. ServeSuccessor is idempotent: the same successor again gives the same answer and begins nothing twice. It returns nil only
// once the node serves. Any error is a wait, and the same is asked again; so an end of ctx may leave it half done.
type SuccessorServer interface {
	ServeSuccessor(ctx context.Context, s ActivatedSuccessor) (Served, error)
}
