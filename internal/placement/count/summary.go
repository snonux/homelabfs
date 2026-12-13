package count

import (
	"crypto/sha256"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Continuity values of a PlacementSummary.
const (
	Complete   uint8 = 1
	Continued  uint8 = 2
	Incomplete uint8 = 3
)

// VolumeCount is one member volume's charged requests in a bucket.
type VolumeCount struct {
	Volume   record.UUID
	Requests uint32
}

// Bucket is the Normal-format PlacementBucket.
type Bucket struct {
	ID         uint64
	Flags      uint8
	Identities uint32
	Volumes    []VolumeCount
	Digest     record.Hash
}

// Summary is the HFSNCTL kind-20 PlacementSummary body with its header.
type Summary struct {
	Header      record.ControlHeader
	Serial      uint64
	Previous    *record.Hash
	Continuity  uint8
	Predecessor *record.Launch
	Started     uint64
	First, Last uint64
	Sent        record.Time
	Domains     []record.UUID
	Buckets     []Bucket
}

// Requests is the summary's closure count: the sum of its buckets'
// distinct identities (each identity is charged in one bucket).
func (s Summary) Requests() uint64 {
	var n uint64
	for _, b := range s.Buckets {
		n += uint64(b.Identities)
	}
	return n
}

// Continuation is the verified predecessor state of a CONTINUED chain: the
// predecessor launch, the SHA-256 of its last published summary frame for the
// closure, that summary's serial, the inherited Started, and the counted
// identities and bucket flags loaded from its verified counter checkpoint.
// Verifying the checkpoint file itself is the caller's job.
type Continuation struct {
	Predecessor record.Launch
	Previous    record.Hash
	Serial      uint64
	Started     uint64
	Admissions  []Admission
	Flags       map[uint64]uint8
}

// Continue loads a verified predecessor's counters for closure, before this
// launch built any summary for it. The next summary is CONTINUED when its
// window is clean, and chains to Previous either way.
func (c *Counter) Continue(closure record.UUID, k Continuation) error {
	cs, ok := c.closures[closure]
	if !ok || cs.serial != 0 || cs.cont != nil {
		return fmt.Errorf("%w: continuation after the chain started", ErrInvalid)
	}
	p := k.Predecessor
	if p.Node != c.launch.Node || p.Incarnation == c.launch.Incarnation || p.Incarnation == (record.UUID{}) || k.Serial == 0 || k.Started == 0 {
		return fmt.Errorf("%w: continuation identity", ErrInvalid)
	}
	for _, a := range k.Admissions {
		if a.Closure != closure {
			return fmt.Errorf("%w: continuation closure", ErrInvalid)
		}
		_, vols, err := c.admit(closure, a.Bucket, a.Volumes)
		if err != nil {
			return err
		}
		if o := c.charge(cs, a, vols); o != Counted {
			return fmt.Errorf("%w: continuation identity not counted (%d)", ErrInvalid, o)
		}
	}
	for id, f := range k.Flags {
		if id+LiveBuckets > c.newest {
			c.flag(cs, id, f)
		}
	}
	kk := k
	kk.Admissions, kk.Flags = nil, nil
	cs.cont, cs.started = &kk, k.Started
	return nil
}

// Summarize builds the closure's summary for the window ending at bucket
// last, sent at wall time sent, and its canonical frame. The header must name
// this launch as sender and the closure. State (serial, chain, published
// buckets) advances only when the frame was built.
func (c *Counter) Summarize(h record.ControlHeader, closure record.UUID, last uint64, sent record.Time) ([]byte, Summary, error) {
	cs, ok := c.closures[closure]
	if !ok || h.Closure != closure || h.Sender != c.launch {
		return nil, Summary{}, fmt.Errorf("%w: summary header", ErrInvalid)
	}
	if last < WindowBuckets {
		return nil, Summary{}, fmt.Errorf("%w: window end %d", ErrInvalid, last)
	}
	c.Advance(last)
	first := last - (WindowBuckets - 1)
	if first+LiveBuckets <= c.newest {
		return nil, Summary{}, fmt.Errorf("%w: window %d..%d left the live range", ErrInvalid, first, last)
	}
	s := Summary{Header: h, Started: cs.started, First: first, Last: last, Sent: sent, Domains: append([]record.UUID(nil), c.domList...)}
	clean := first >= cs.started
	for id := first; id <= last; id++ {
		b := cs.view(id)
		clean = clean && b.Flags == 0
		s.Buckets = append(s.Buckets, b)
	}
	cs.chain(&s, clean)
	frame, err := EncodeSummary(s)
	if err != nil {
		return nil, Summary{}, err
	}
	cs.serial, cs.last, cs.cont = s.Serial, sha256.Sum256(frame), nil
	if last > cs.published {
		cs.published = last
	}
	return frame, s, nil
}

// chain sets serial, Previous, continuity and Predecessor.
func (cs *closureState) chain(s *Summary, clean bool) {
	s.Continuity = Incomplete
	if clean {
		s.Continuity = Complete
	}
	switch {
	case cs.serial > 0:
		prev := cs.last
		s.Serial, s.Previous = cs.serial+1, &prev
	case cs.cont != nil:
		prev := cs.cont.Previous
		s.Serial, s.Previous = cs.cont.Serial+1, &prev
		if clean {
			pred := cs.cont.Predecessor
			s.Continuity, s.Predecessor = Continued, &pred
		}
	default:
		s.Serial = 1
	}
}

// view is the wire form of one bucket, with RESTART before Started.
func (cs *closureState) view(id uint64) Bucket {
	out := Bucket{ID: id, Volumes: make([]VolumeCount, len(cs.members))}
	for i, m := range cs.members {
		out.Volumes[i].Volume = m
	}
	b := cs.buckets[id]
	if b == nil {
		b = &bucket{}
	}
	out.Flags = b.flags
	if id < cs.started {
		out.Flags |= FlagRestart
	}
	if b.cells {
		out.Identities = b.identities
		for i, v := range b.volumes {
			out.Volumes[i].Requests = v
		}
	}
	out.Digest = b.digest()
	return out
}
