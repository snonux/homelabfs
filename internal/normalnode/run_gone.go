package normalnode

import (
	"context"
	"fmt"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/transport"
)

// A start of A and B needs each frame of a slot on both of their disks (docs/spec/Transactions/18-one-node-away.md, item 8). A third node that is cut
// off behind a write leaves its last frames on its own disk and in A's memory. A fills its own copy from there (fillGone), and here it
// passes on to B what B's copy lacks of it: the exact bytes, which B's receiver takes as from the node itself. The same if the node is there and only
// its link with B is cut: then A sees that B's copy stands still.
//
// Only a node with starts takes frames of another creator on a bulk connection, and only from A (catchUpTransport.passes), so only such an A sends them.

const (
	// passLimit is after how much time a step sends no further frame, and passCut the limit for one that hangs: that ends the connection.
	passLimit, passCut = 2 * time.Second, 10 * time.Second
	// passAgain is how long B has to say that it has what was sent. Its receiver checkpoints come about once a second.
	passAgain = 5 * time.Second
	// passPatience is how long B's copy may stand still before A sends frames of a node that has a session with A.
	passPatience = 3 * time.Second
)

// passedOn is what A knows of one stream at B, and what went there on one connection.
type passedOn struct {
	to    *bulkPeer
	upTo  uint64
	at    time.Time
	has   uint64    // what B confirmed at the last look, and since when
	since time.Time // zero: B lacked nothing
	clear uint64    // from has up to here are only receiver checkpoints, so that a long end is read once
}

// passGone is a step's part at A.
func (c *CatchUp) passGone(ctx context.Context, r *catchUpRound, a record.NormalAuthority) {
	if c.self != a.Sequencer || c.roles.runs == nil || c.roles.runs.starts == nil {
		return
	}
	links := c.transport.carrier.readyLinks()
	with := func(node record.UUID) bool {
		return slices.ContainsFunc(links, func(l carrierLink) bool { return l.launch.Node == node })
	}
	b := a.OwnerPartner
	if !slices.ContainsFunc(links, func(l carrierLink) bool { return l.launch == b }) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, passCut)
	defer cancel()
	end := time.Now().Add(passLimit)
	for _, s := range r.receiver.Copies() {
		if s.Epoch != r.volume.Epoch || s.Origin == b.Node {
			continue
		}
		if r.passed == nil {
			r.passed = map[record.OriginStream]*passedOn{}
		}
		if r.passed[s] == nil {
			r.passed[s] = &passedOn{}
		}
		patience := time.Duration(0)
		if with(s.Origin) { // it sends its frames itself, if it has a session with B
			patience = passPatience
		}
		c.o.Report("frames of another node, from A to B", s.Origin, c.passOn(ctx, r, b, s, r.passed[s], patience, end))
	}
}

// passOn sends B what it does not have yet of A's copy of s, once it lacked that for patience.
func (c *CatchUp) passOn(ctx context.Context, r *catchUpRound, b record.Launch, s record.OriginStream, p *passedOn, patience time.Duration, end time.Time) error {
	has, through := c.transport.table.durable(b, s), r.receiver.Status(s).Through
	if has != p.has {
		p.has, p.since = has, time.Time{}
	}
	from := max(has, p.clear)
	if from >= through {
		p.since = time.Time{}
		return nil
	}
	if p.since.IsZero() {
		p.since = time.Now()
	}
	if time.Since(p.since) < patience {
		return nil
	}
	src, err := r.receiver.Copy(s)
	if err != nil {
		return err
	}
	if base, _, err := src.BoundsWithin(ctx); err != nil || has+1 < base {
		return err // B has what was trimmed here, or no start could have been agreed, and it says so soon
	}
	last, err := lastOwed(ctx, src, from+1, through)
	if err != nil || last <= has {
		if err == nil {
			p.clear = through
		}
		return err
	}
	to, err := c.transport.connect(ctx, b, false)
	if err != nil {
		return err
	}
	if p.to != to || p.upTo > has && time.Since(p.at) > passAgain {
		p.to, p.upTo = to, 0
	}
	for next := max(has, p.upTo) + 1; next <= last && time.Now().Before(end); next++ {
		var frame []byte
		if _, err = src.EachBackIn(ctx, next, next, func(data []byte, _ record.NormalRef) (bool, error) {
			frame = slices.Clone(data)
			return false, nil
		}); err == nil && frame == nil {
			err = fmt.Errorf("frame %d of the copy cannot be read: %w", next, fsapi.Unavailable)
		}
		if err == nil {
			err = to.pass(ctx, frame)
		}
		if err != nil {
			break
		}
		p.upTo, p.at = next, time.Now()
	}
	return err
}

// lastOwed is the last frame from first to last that is not a receiver checkpoint, or 0: no copy confirms those that end a stream.
func lastOwed(ctx context.Context, src *segment.OriginSource, first, last uint64) (owed uint64, err error) {
	_, err = src.EachBackIn(ctx, first, last, func(data []byte, ref record.NormalRef) (bool, error) {
		f, err := record.DecodeNormal(data)
		if err != nil {
			return false, err
		}
		if _, err := receiver.ValidateCheckpoint(f); err == nil {
			return true, nil
		}
		owed = ref.Sequence
		return false, nil
	})
	return owed, err
}

// pass sends a frame beside those of the Sender, whose streams are others.
func (p *bulkPeer) pass(ctx context.Context, frame []byte) error {
	correlation, err := newCorrelation()
	if err != nil {
		return err
	}
	return p.conn.Send(ctx, transport.Data, p.closure, correlation, frame)
}

// passes: from may send this node frames that another node made. They change nothing but a copy, and the receiver takes only what fits behind it.
func (c *CatchUp) passes(from record.UUID) bool {
	a, _, _, ok := c.repl.installedAt()
	return ok && c.roles.runs != nil && c.roles.runs.starts != nil && from == a.Sequencer.Node && c.self.Node == a.OwnerPartner.Node
}
