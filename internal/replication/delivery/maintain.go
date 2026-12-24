package delivery

import (
	"context"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// Maintain runs fn on the held stream's source while no pass, SetReplicas or
// Close runs (task 105: the retention GC trims a held source). fn gets the
// durable evidence of this moment: what the passes derive from, with every held
// frame in Frames, after a fresh scan of every held journal. When fn reports that
// the source's retained base changed, with or without an error, the sender forgets
// its scan of that stream and rescans it from the new base on its next pass; sessions and reported checkpoints stay. fn must not call the Sender. A pass
// that waits for fn may be cut by its own deadline and is then retried.
func (s *Sender) Maintain(ctx context.Context, stream record.OriginStream, fn func(in Input, src *segment.OriginSource) (changed bool, err error)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.holding(stream)
	if h == nil {
		return fmt.Errorf("delivery: maintained stream is not held")
	}
	for _, o := range s.held {
		if err := o.scan(ctx); err != nil {
			return err
		}
	}
	changed, err := fn(s.singleFrames(), h.Source)
	if changed {
		*h = heldState{Held: h.Held}
	}
	return err
}

// singleFrames is input with the held frames one by one, for one who looks at each.
func (s *Sender) singleFrames() Input {
	in := s.input()
	var frames []Frame
	for _, r := range in.Runs {
		frames = r.appendTo(frames)
	}
	in.Frames, in.Runs = append(frames, in.Frames...), nil
	return in
}
