package normalnode

// The second disk of a write whose origin keeps no copy of the volume: node D of four
// (docs/design/Fourth-node.md, "What a takeover needs of D"; origin/covered.go).
//
// Such a node sends its choice to A once a replica other than A has said, by a receiver
// checkpoint, that it has the frame on its disk. Three things make that quick, where a catch-up
// has a second for each:
//   - the node delivers at once when it has chosen, not with the next tick;
//   - B writes its checkpoint at once when it took such a choice, and sends it. C does so with its
//     next tick, so without B a write of D takes about a second;
//   - the node looks at each PROGRESS that comes in.
//
// Its slot is open until then, and with it the writes of all nodes. So it asks for no grant while
// it has no READY session with a node that could confirm (noSecondDisk), and a dial to one that
// answers nothing does not hold up the delivery to the other (spareDialPatience).
//
// It needs the mesh: with CatchUpOptions.Returns only A knows the node, and the origin waits for
// nobody. A takeover rests on the rule (selection.FrontierNoCopy) and sees nowhere that it was left
// out, so with the keys of one such a node does not serve there (errNoSecondDisk).

import (
	"context"
	"fmt"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// errNoSecondDisk: nothing here would have a choice of this node wait for a second disk.
var errNoSecondDisk = fmt.Errorf("%w: this node keeps no copy of the volume, and it can be taken over: it serves only with the sessions of every node (all_origin_retention)", ErrNotReady)

// spareDialPatience is how long such a node's delivery pass waits for a dial.
const spareDialPatience = 50 * time.Millisecond

// keepsNoCopy reports whether node has no copy of the volume of stream under a.
func keepsNoCopy(a record.NormalAuthority, volume, node record.UUID) bool {
	return !slices.ContainsFunc(a.Volumes, func(v record.NormalVolume) bool {
		return v.Volume == volume && slices.Contains(v.Replicas, node)
	})
}

// secondDisk is origin.Config.Covered for a node that keeps no copy, else nil.
func (s *roleState) secondDisk(a record.NormalAuthority, stream record.OriginStream) func(record.NormalRef) bool {
	c := s.catchUp.Load()
	if c == nil || c.o.Returns || !keepsNoCopy(a, stream.Volume, s.local.Node) {
		return nil
	}
	return func(ref record.NormalRef) bool {
		for _, v := range a.Volumes {
			if v.Volume == stream.Volume && slices.ContainsFunc(v.Replicas, func(node record.UUID) bool {
				now, known := c.repl.auth.Expected(node)
				return known && node != a.Sequencer.Node && c.transport.table.durable(now, ref.Stream) >= ref.Sequence
			}) {
				return true
			}
		}
		if d := c.delivers.Load(); d != nil {
			d.now()
		}
		return false
	}
}

// noSecondDisk reports whether this node keeps no copy and no node that could confirm a choice
// of it has a READY session with it. A write would only stop the others then.
func (r *Replication) noSecondDisk(a record.NormalAuthority) bool {
	c := r.roles.catchUp.Load()
	if c == nil || c.o.Returns || len(a.Volumes) != 1 || !keepsNoCopy(a, a.Volumes[0].Volume, r.local.Node) {
		return false
	}
	return !slices.ContainsFunc(c.transport.carrier.readyLinks(), func(l carrierLink) bool {
		return l.launch != a.Sequencer && slices.Contains(a.Volumes[0].Replicas, l.launch.Node)
	})
}

// confirmedMore has this node's origin look again at what waits for a second disk. It runs on
// the carrier's worker. An error is one of the session with A, which ends then.
func (c *CatchUp) confirmedMore(ctx context.Context) {
	o, err := c.repl.Origin()
	if err != nil {
		return // no session with A was READY yet
	}
	if err := o.SecondDisk(ctx); err == nil {
		return
	} else if a, _, _, ok := c.repl.installedAt(); ok {
		c.transport.carrier.endsWith(a.Sequencer, err)
	}
}

// endsWith ends the session with to, as sendOrEnd does, because of err.
func (s *SessionCarrier) endsWith(to record.Launch, err error) {
	l, gone := s.link(to)
	if gone != nil {
		return
	}
	s.mu.Lock()
	s.lastErr = err
	s.closing = append(s.closing, l.header.Session)
	s.mu.Unlock()
	s.signal()
}

// tookChoice is told of each frame that this node's copy took. If it is a choice of a node that
// keeps no copy, and this node is B, its checkpoint is written and sent at once.
func (c *CatchUp) tookChoice(r *catchUpRound, frame []byte, reply receiver.Reply) {
	if reply.Action != receiver.Appended || r.starts == nil || r.starts.partner != c.self.Node || slices.Contains(r.volume.Replicas, reply.Stream.Origin) {
		return
	}
	if ref, err := record.NormalReference(frame); err != nil || ref.Kind != record.NormalChoiceKind {
		return
	}
	r.receiver.Urge(reply.Stream)
	select {
	case c.urged <- struct{}{}:
	default:
	}
}

// confirm writes and sends the checkpoints that somebody waits for, between two steps.
func (c *CatchUp) confirm(ctx context.Context) {
	a, _, generation, ok := c.repl.installedAt()
	r := c.current()
	if !ok || r == nil || r.generation != generation || r.receiver == nil || c.repl.auth.Permitted(c.self) == 0 {
		return
	}
	if err := r.flush(ctx); err != nil {
		return // the next step says so
	}
	checkpoints, err := r.receiver.Checkpoints()
	if err != nil {
		return
	}
	c.transport.pushTo(ctx, checkpoints, func(l record.Launch) bool { return keepsNoCopy(a, r.volume.Volume, l.Node) })
}
