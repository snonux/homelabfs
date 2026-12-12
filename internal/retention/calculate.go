package retention

import (
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/delivery"
)

// streamState is one stream of the segment inventory under calculation.
type streamState struct {
	stream  record.OriginStream
	segs    []Segment
	tail    uint64
	keep    uint64
	blocked bool
}

type calc struct {
	in      Input
	lag     []delivery.Lag
	streams map[record.OriginStream]*streamState
	order   []*streamState
	global  bool // a volume-wide unknown blocks every stream
	reasons []Reason
}

// Calculate computes the retention report for one volume. It is a pure
// function of in: the same evidence in any order gives the same report.
func Calculate(in Input) Report {
	c := &calc{in: in, lag: delivery.Derive(in.Delivery).Lag, streams: map[record.OriginStream]*streamState{}}
	c.inventory()
	c.origins()
	c.replicas()
	c.surveys()
	for _, p := range in.Pins {
		c.pin(p)
	}
	c.recoveryHolds()
	return c.report()
}

// inventory groups segments per stream; only a contiguous run whose open
// segment (if any) is last is a known inventory.
func (c *calc) inventory() {
	for _, g := range c.in.Segments {
		s := c.streams[g.Stream]
		if s == nil {
			s = &streamState{stream: g.Stream}
			c.streams[g.Stream] = s
			c.order = append(c.order, s)
		}
		s.segs = append(s.segs, g)
	}
	slices.SortFunc(c.order, func(a, b *streamState) int { return compareStream(a.stream, b.stream) })
	for _, s := range c.order {
		slices.SortFunc(s.segs, func(a, b Segment) int { return compareSegment(a, b) })
		s.tail = s.segs[len(s.segs)-1].Last
		s.keep = s.tail + 1
		if problem := inventoryProblem(s.segs); problem != "" {
			c.block(CategoryInventory, s.stream, record.Launch{}, "", problem)
		}
	}
}

func inventoryProblem(segs []Segment) string {
	for i, g := range segs {
		switch {
		case g.First == 0 || g.Last < g.First || g.Bytes < 0:
			return fmt.Sprintf("segment %d-%d is malformed", g.First, g.Last)
		case !g.Closed && i != len(segs)-1:
			return fmt.Sprintf("open segment %d-%d is not the last", g.First, g.Last)
		case i > 0 && g.First != segs[i-1].Last+1:
			return fmt.Sprintf("segments %d-%d and %d-%d are not contiguous", segs[i-1].First, segs[i-1].Last, g.First, g.Last)
		}
	}
	return ""
}

// origins applies each stream's highest protected source release. Without
// one, the origin still owns the whole stream.
func (c *calc) origins() {
	through := map[record.OriginStream]uint64{}
	released := map[record.OriginStream]bool{}
	for _, r := range c.in.Releases {
		through[r.Stream] = max(through[r.Stream], r.Through)
		released[r.Stream] = true
	}
	for _, s := range c.order {
		t := through[s.stream]
		switch {
		case !released[s.stream] || t == 0:
			c.hold(CategoryOrigin, s.stream, record.Launch{}, "", 1, "no protected source release")
		case t > s.tail:
			c.block(CategoryOrigin, s.stream, record.Launch{}, "", fmt.Sprintf("release through %d beyond inventory tail %d", t, s.tail))
		case t < s.tail:
			c.hold(CategoryOrigin, s.stream, record.Launch{}, "", t+1, "source released only through an earlier frame")
		}
	}
}

// replicas keeps, for every assigned replica launch and every stream it does
// not create, the frames after its verified durable checkpoint.
func (c *calc) replicas() {
	type pair struct {
		replica record.Launch
		stream  record.OriginStream
	}
	lag := map[pair]delivery.Lag{}
	for _, l := range c.lag {
		lag[pair{l.Replica, l.Stream}] = l
	}
	for _, r := range distinctLaunches(c.in.Delivery.Replicas) {
		for _, s := range c.order {
			if s.stream.Origin == r.Node {
				continue // the creator holds its own stream
			}
			l, ok := lag[pair{r, s.stream}]
			c.replicaLag(r, s, l, ok)
		}
	}
}

func (c *calc) replicaLag(r record.Launch, s *streamState, l delivery.Lag, ok bool) {
	switch {
	case !ok:
		c.block(CategoryReplica, s.stream, r, "", "no derived lag (rejected or ambiguous replica launch)")
		return
	case l.State == delivery.StateUnknown:
		c.block(CategoryReplica, s.stream, r, "", "UNKNOWN: no durable receiver checkpoint")
		return
	case l.State == delivery.StateConflict:
		c.block(CategoryReplica, s.stream, r, "", "CONFLICT")
		return
	case l.State == delivery.StateLost:
		c.block(CategoryReplica, s.stream, r, "", "LOST: needs a recorded resync policy transition")
		return
	}
	if l.Through < s.tail {
		c.hold(CategoryReplica, s.stream, r, "", l.Through+1, "durable checkpoint below the inventory tail")
	}
	if slices.Contains(l.Causes, delivery.CauseCheckpointBlocked) {
		c.hold(CategoryReplica, s.stream, r, "", l.Through+1, "CHECKPOINT_BLOCKED")
	}
}

// surveys blocks every stream for each pin category nobody surveyed.
func (c *calc) surveys() {
	for _, cat := range PinCategories {
		if !slices.Contains(c.in.Surveyed, cat) {
			c.block(cat, record.OriginStream{}, record.Launch{}, "", "category not surveyed")
		}
	}
}

func (c *calc) pin(p Pin) {
	switch {
	case p.Category != CategoryRecovery && !slices.Contains(PinCategories, p.Category):
		c.block(CategoryInventory, p.Stream, record.Launch{}, p.ID, "pin with an invalid category")
	case p.From == 0:
		c.block(p.Category, p.Stream, record.Launch{}, p.ID, "pin without a position")
	default:
		c.hold(p.Category, p.Stream, record.Launch{}, p.ID, p.From, "pinned")
	}
}

func (c *calc) recoveryHolds() {
	if c.in.Holds == nil {
		c.block(CategoryRecovery, record.OriginStream{}, record.Launch{}, "", "no recovery hold source")
		return
	}
	pins, err := c.in.Holds.RecoveryHolds(c.in.Delivery.Volume)
	if err != nil {
		c.block(CategoryRecovery, record.OriginStream{}, record.Launch{}, "", "recovery hold survey failed: "+err.Error())
		return
	}
	for _, p := range pins {
		p.Category = CategoryRecovery
		c.pin(p)
	}
}

// hold records a dependency keeping s from keep on.
func (c *calc) hold(cat Category, s record.OriginStream, r record.Launch, id string, keep uint64, detail string) {
	c.reasons = append(c.reasons, Reason{Category: cat, Stream: s, Replica: r, ID: id, Keep: keep, Detail: detail})
	if st := c.streams[s]; st != nil {
		st.keep = min(st.keep, keep)
	}
}

// block records unknown evidence. A zero stream blocks every stream.
func (c *calc) block(cat Category, s record.OriginStream, r record.Launch, id, detail string) {
	c.reasons = append(c.reasons, Reason{Category: cat, Stream: s, Replica: r, ID: id, Unknown: true, Detail: detail})
	if s == (record.OriginStream{}) {
		c.global = true
	} else if st := c.streams[s]; st != nil {
		st.blocked = true
	}
}
