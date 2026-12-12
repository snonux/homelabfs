package retention

import (
	"errors"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/delivery"
)

// Fixture: volume v, outside origin O (not in R) whose stream sO holds frames
// 1..12 in three segments of four (the last one open), replicas r1 and r2.
var (
	volV   = uid(0x10)
	nodeO  = uid(0x20)
	nodeR1 = uid(0x31)
	nodeR2 = uid(0x32)
	lifeO  = record.Launch{Node: nodeO, Incarnation: uid(0x60)}
	lifeR1 = record.Launch{Node: nodeR1, Incarnation: uid(0x41)}
	lifeR2 = record.Launch{Node: nodeR2, Incarnation: uid(0x42)}
	oldR2  = record.Launch{Node: nodeR2, Incarnation: uid(0x52)}
	sO     = stream(nodeO)
	t0     = time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
)

const frameBytes = 100

func uid(b byte) record.UUID {
	var u record.UUID
	u[0], u[15] = b, b
	return u
}

func stream(origin record.UUID) record.OriginStream {
	return record.OriginStream{Volume: volV, Epoch: 1, Origin: origin, Journal: uid(origin[0] + 1)}
}

func ref(s record.OriginStream, seq uint64, creator record.Launch, kind uint16) record.NormalRef {
	r := record.NormalRef{Stream: s, Sequence: seq, Creator: creator, Kind: kind}
	r.SHA256[0], r.SHA256[1], r.SHA256[2], r.SHA256[3] = s.Origin[0], byte(seq), byte(seq>>8), byte(kind)
	return r
}

func originFrame(seq uint64) delivery.Frame {
	return delivery.Frame{Ref: ref(sO, seq, lifeO, record.NormalFragmentKind), Bytes: frameBytes}
}

// checkpointFrames returns holder's checkpoint at position pos of its own
// stream asserting sO through `through`, plus the holder frame it needs.
func checkpointFrames(holder record.Launch, pos, through uint64) (delivery.Checkpoint, delivery.Frame) {
	f := record.NormalFrontier{Stream: sO, Received: through, Durable: through}
	if through > 0 {
		last := ref(sO, through, lifeO, record.NormalFragmentKind)
		f.Sources = []record.SourceCoverage{{Stream: sO, Holder: holder, Through: through, Last: last}}
	}
	at := ref(stream(holder.Node), pos, holder, record.NormalFrontierKind)
	return delivery.Checkpoint{Frame: at, Frontier: f}, delivery.Frame{Ref: at, Bytes: frameBytes}
}

func segments() []Segment {
	return []Segment{
		{Stream: sO, First: 1, Last: 4, Bytes: 4 * frameBytes, Closed: true, FirstAt: t0, ClosedAt: t0.Add(time.Minute)},
		{Stream: sO, First: 5, Last: 8, Bytes: 4 * frameBytes, Closed: true, FirstAt: t0.Add(time.Minute), ClosedAt: t0.Add(2 * time.Minute)},
		{Stream: sO, First: 9, Last: 12, Bytes: 4 * frameBytes, FirstAt: t0.Add(2 * time.Minute)},
	}
}

type holds struct {
	pins []Pin
	err  error
}

func (h holds) RecoveryHolds(record.UUID) ([]Pin, error) { return h.pins, h.err }

var errHolds = errors.New("recovery survey failed")

// baseInput has both replicas durably current through 12, a release through
// 12, every category surveyed and ample capacity: segments 1-4 and 5-8 are
// reclaimable, 9-12 is open.
func baseInput() Input {
	in := Input{
		Now:      t0.Add(time.Hour),
		Delivery: delivery.Input{Volume: volV, Replicas: []record.Launch{lifeR1, lifeR2}},
		Segments: segments(),
		Releases: []Release{{Stream: sO, Through: 12}},
		Surveyed: append([]Category{}, PinCategories...),
		Holds:    holds{},
		Capacity: Capacity{Total: 1 << 20, Used: 1200, Reserve: 1 << 10, MaxRecord: frameBytes, ThrottleMargin: 1 << 10},
		Queues:   []Queue{{Replica: lifeR1, Limit: 1 << 12}, {Replica: lifeR2, Limit: 1 << 12}},
	}
	for seq := uint64(1); seq <= 12; seq++ {
		in.Delivery.Frames = append(in.Delivery.Frames, originFrame(seq))
	}
	setThrough(&in, lifeR1, 12)
	setThrough(&in, lifeR2, 12)
	return in
}

// setThrough replaces holder's checkpoint evidence with one at `through`.
func setThrough(in *Input, holder record.Launch, through uint64) {
	frames := in.Delivery.Frames[:0:0]
	for _, f := range in.Delivery.Frames {
		if f.Ref.Creator != holder {
			frames = append(frames, f)
		}
	}
	cps := in.Delivery.Checkpoints[:0:0]
	for _, c := range in.Delivery.Checkpoints {
		if c.Frame.Creator != holder {
			cps = append(cps, c)
		}
	}
	c, f := checkpointFrames(holder, 1, through)
	in.Delivery.Frames, in.Delivery.Checkpoints = append(frames, f), append(cps, c)
}

// dropCheckpoint removes holder's checkpoint, keeping its own-stream frame.
func dropCheckpoint(in *Input, holder record.Launch) {
	cps := in.Delivery.Checkpoints[:0:0]
	for _, c := range in.Delivery.Checkpoints {
		if c.Frame.Creator != holder {
			cps = append(cps, c)
		}
	}
	in.Delivery.Checkpoints = cps
}
