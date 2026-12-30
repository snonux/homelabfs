package normalnode

import (
	"fmt"
	"sync"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// maxStated bounds the streams of statedDurable. An origin has one for each volume.
const maxStated = 64

// statedDurable is how far each origin stream reaches on its own disk, by the origin's word:
// the highest DURABLE that A was told, for any kind of frame, with or without that frame
// (Takeover part 1, T2). It outlives the session, unlike earlyDurable: a disk that has less
// when the origin comes back has lost something.
type statedDurable struct {
	mu sync.Mutex
	at map[record.OriginStream]uint64
}

func (s *statedDurable) note(d record.Durable) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, known := s.at[d.Stream]; !known && len(s.at) >= maxStated {
		return fmt.Errorf("normalnode: DURABLE for more than %d streams: %w", maxStated, fsapi.Invalid)
	}
	if s.at == nil {
		s.at = map[record.OriginStream]uint64{}
	}
	s.at[d.Stream] = max(s.at[d.Stream], d.Through)
	return nil
}

func (s *statedDurable) assertions() []segment.DurableAssertion {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []segment.DurableAssertion
	for stream, through := range s.at {
		out = append(out, segment.DurableAssertion{Stream: stream, Through: through})
	}
	return out
}
