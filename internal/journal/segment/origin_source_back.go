package segment

import (
	"context"

	"git.buetow.org/homelabfs/internal/ctxlock"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// EachBack hands the exact frames of the verified suffix to do, the last one first, until it
// says false or they end, and returns the first sequence of the suffix. For a reader that
// wants the newest ones and has little time: like every read it holds back no append, and it
// waits for a running one no longer than ctx. Frames that come later are not among them. A
// trim that runs meanwhile can take frames away; then it ends with an error.
func (s *OriginSource) EachBack(ctx context.Context, do func(data []byte, ref record.NormalRef) (more bool, err error)) (first uint64, err error) {
	if err := ctxlock.Lock(ctx, &s.mu); err != nil {
		return 0, err
	}
	first, next := s.first, s.next
	s.mu.Unlock()
	for n := next; n > first; n-- {
		if err := ctx.Err(); err != nil {
			return first, err
		}
		data, err := s.readFrame(ctx, n-1)
		if err != nil {
			return first, err
		}
		ref, err := record.NormalReference(data)
		if err != nil {
			return first, err
		}
		if more, err := do(data, ref); err != nil || !more {
			return first, err
		}
	}
	return first, nil
}
