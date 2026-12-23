package normalnode

import "git.buetow.org/homelabfs/internal/journal/record"

// JournalsLeft is how many more journals fit before a bound of this node is
// reached (task hc5; docs/spec/Checkpoints-W3-cleanup.md, "How many journals an
// epoch has room for"). Every restart of a node begins one, and none stops to
// count before the next epoch.
type JournalsLeft struct {
	// Streams: journals of all nodes until no closure checkpoint can list them.
	// Then nothing is trimmed any more.
	Streams int
	// CheckpointRoom: streams of other nodes until the own stream takes no new
	// work (segment.ReserveState.StreamsLeft). Nil without the reserve.
	CheckpointRoom *int
}

// JournalsLeft reports the state for volume, nil while no round of it runs.
func (c *CatchUp) JournalsLeft(volume record.UUID) *JournalsLeft {
	if c == nil {
		return nil
	}
	r := c.current()
	if r == nil || r.volume.Volume != volume {
		return nil
	}
	known := 1 + len(r.earlier)
	if r.receiver != nil {
		known += len(r.receiver.Copies())
	}
	// A node outside R(v) has no copies, but hears of the streams.
	left := &JournalsLeft{Streams: max(0, maxStreams-max(known, c.transport.table.most()))}
	if s := r.own.Reserve(); s.Withheld > 0 {
		left.CheckpointRoom = &s.StreamsLeft
	}
	return left
}

// most is the largest number of streams that one lifetime reported.
func (t *progressTable) most() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := 0
	for _, streams := range t.latest {
		n = max(n, len(streams))
	}
	return n
}
