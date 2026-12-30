package segment

import (
	"context"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// LookAtOriginSource verifies a stream that nobody has open in full, as an open does, and changes
// nothing: no sync, no directory, no repair, no lock (task ad5, T9). The result reads, and refuses every
// append. A stream that surely ends in one cut write, of a frame or of a seal, is read up to its
// last whole frame, and end says what is behind it; what may be more than that is an error, as is all
// other damage.
//
// The caller makes sure that nobody writes to the stream until it has read what it wants, or throws
// away what it read. A frame may be whole here and not durable yet: only an open syncs it.
func LookAtOriginSource(ctx context.Context, backend Backend, stream record.OriginStream, limits OriginLimits) (s *OriginSource, end *OwnCutEnd, err error) {
	return lookFrom(ctx, ReadOnly(backend), stream, limits, nil)
}

// lookFrom goes on behind the frames of progress, and notes there how far it came. Nil begins at the first one.
func lookFrom(ctx context.Context, backend Backend, stream record.OriginStream, limits OriginLimits, progress *originProgress) (s *OriginSource, end *OwnCutEnd, err error) {
	s, refused := openVerifiedFrom(ctx, backend, stream, limits, false, progress)
	if refused == nil {
		return s, nil, nil
	}
	if ctx.Err() != nil {
		return nil, nil, refused // the time is over, which says nothing of the stream
	}
	end, err = findOwnCutEnd(ctx, backend, stream, limits, progress)
	if err != nil {
		return nil, nil, err
	}
	if end == nil { // it was whole a moment later: somebody writes, or a read failed once
		return nil, nil, refused
	}
	s, err = openVerifiedFrom(ctx, withoutFile{Backend: backend, dir: OriginDirectory(stream), name: end.Name}, stream, limits, false, progress)
	return s, end, err
}
