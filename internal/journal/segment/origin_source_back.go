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
	first, next, err := s.BoundsWithin(ctx)
	if err != nil {
		return 0, err
	}
	_, err = s.EachBackIn(ctx, first, next-1, do)
	return first, err
}

// EachBackIn is EachBack from frame last down to frame first, for a reader that has the others already. With an
// error, at is the frame that could not be read, or not be reached in the time of ctx.
func (s *OriginSource) EachBackIn(ctx context.Context, first, last uint64, do func(data []byte, ref record.NormalRef) (more bool, err error)) (at uint64, err error) {
	return s.EachDecodedBackIn(ctx, first, last, func(data []byte, f record.NamedFrame) (bool, error) { return do(data, f.Ref) })
}

// EachDecodedBackIn is EachBackIn for a reader that wants what the frames say too: each was decoded to check it.
func (s *OriginSource) EachDecodedBackIn(ctx context.Context, first, last uint64, do func(data []byte, f record.NamedFrame) (more bool, err error)) (at uint64, err error) {
	for n := last; n >= max(first, 1); n-- {
		if err := ctx.Err(); err != nil {
			return n, err
		}
		data, f, err := s.readNamed(ctx, n)
		if err != nil {
			return n, err
		}
		if more, err := do(data, f); err != nil || !more {
			return n, err
		}
	}
	return 0, nil
}

// Releases says that a trim takes the files of the frames below first now, as its anchor is on the disk. Those files are gone
// before Reopen moves the view, and until then nobody else could tell a released frame from a lost one.
func (s *OriginSource) Releases(first uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.released = max(s.released, first)
}

// BoundsWithin gives the verified suffix, which ends before next, without what a running trim releases. It waits for a running append
// no longer than ctx.
func (s *OriginSource) BoundsWithin(ctx context.Context) (first, next uint64, err error) {
	if err := ctxlock.Lock(ctx, &s.mu); err != nil {
		return 0, 0, err
	}
	defer s.mu.Unlock()
	return max(s.first, s.released), s.next, nil
}
