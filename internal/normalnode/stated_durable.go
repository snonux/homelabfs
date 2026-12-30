package normalnode

import (
	"fmt"
	"sync"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// maxStated bounds the streams of one node in statedDurable. An origin has one for each volume.
const maxStated = 64

// statedDurable is how far each origin stream reaches on its own disk, by the origin's word:
// the last frame of the highest DURABLE that A took, for any kind of frame, with or without
// that frame (Takeover part 1, T2). It outlives the session, unlike earlyDurable: a disk that
// has less when the origin comes back has lost something.
type statedDurable struct {
	mu   sync.Mutex
	node map[record.UUID]map[record.OriginStream]record.NormalRef
}

// note takes d, whose Last is of the node that sent it.
func (s *statedDurable) note(d record.Durable) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	node := d.Last.Stream.Origin
	at := s.node[node]
	last, known := at[d.Last.Stream]
	switch {
	case !known && len(at) >= maxStated:
		return fmt.Errorf("normalnode: DURABLE of one node for more than %d streams: %w", maxStated, fsapi.Invalid)
	case known && last.Sequence == d.Last.Sequence && last != d.Last:
		return fmt.Errorf("normalnode: DURABLE for two frames at one position: %w", fsapi.Invalid)
	case known && last.Sequence >= d.Last.Sequence:
		return nil
	}
	if s.node == nil {
		s.node = map[record.UUID]map[record.OriginStream]record.NormalRef{}
	}
	if at == nil {
		at = map[record.OriginStream]record.NormalRef{}
		s.node[node] = at
	}
	at[d.Last.Stream] = d.Last
	return nil
}

func (s *statedDurable) assertions() []segment.DurableAssertion {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []segment.DurableAssertion
	for _, at := range s.node {
		for stream, last := range at {
			out = append(out, segment.DurableAssertion{Stream: stream, Through: last.Sequence})
		}
	}
	return out
}

// last is the frame that the origin of stream spoke of last.
func (s *statedDurable) last(stream record.OriginStream) (record.NormalRef, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ref, ok := s.node[stream.Origin][stream]
	return ref, ok
}
