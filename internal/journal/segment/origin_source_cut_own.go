package segment

import (
	"context"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// A cut end of a node's own stream (docs/spec/Checkpoints-W3-daemon-retention.md, "A torn earlier journal"). For a copy the
// origin still has the whole frame, so OpenCutCopy moves the end by itself. An own stream
// has no such second source: another node can have the frame, or can have been told of it.
// So the look and the move are two steps here, and what lies between them, the search for
// anybody who names the frame and the operator's word, is the caller's.

// OwnCutEnd is what a cut write left at the end of an own stream, still in its place.
type OwnCutEnd struct {
	CutEnd
	// Name is the file in the stream's directory that Path will take the bytes of.
	Name string
	// Bytes are the bytes of that file.
	Bytes []byte
	// Last is the last whole frame, nil if there is none.
	Last *record.NormalRef
}

// frameCreatorAt is behind the operation, which is behind the sequence.
const frameCreatorAt = frameIdentityTo + 16

// Creator is the launch that wrote the cut frame, as far as so much of it is there. It is damage if that is of another node than the
// stream.
func (e *OwnCutEnd) Creator() (l record.Launch, known bool, err error) {
	if e.Seal || len(e.Bytes) < frameCreatorAt+32 {
		return l, false, nil
	}
	copy(l.Node[:], e.Bytes[frameCreatorAt:])
	copy(l.Incarnation[:], e.Bytes[frameCreatorAt+16:])
	if l.Node != e.Stream.Origin || !l.Incarnation.Valid() {
		return l, false, fmt.Errorf("%w: frame %d says that no launch of this node wrote it", ErrNotCutOff, e.Sequence)
	}
	return l, true, nil
}

// FindOwnCutEnd looks whether stream ends in the beginning of a frame or of a seal that
// a kill or a power cut left, by the same conditions as OpenCutCopy. It changes nothing.
// Nil without an error says that the stream ends with a whole frame. Every other damage
// is an error.
func FindOwnCutEnd(ctx context.Context, backend Backend, stream record.OriginStream, limits OriginLimits) (*OwnCutEnd, error) {
	return findOwnCutEnd(ctx, backend, stream, limits, nil)
}

func findOwnCutEnd(ctx context.Context, backend Backend, stream record.OriginStream, limits OriginLimits, progress *originProgress) (*OwnCutEnd, error) {
	limits, err := limits.normalize()
	if err != nil {
		return nil, err
	}
	seen, refused := inspectFrom(ctx, backend, stream, limits, progress)
	if errors.Is(refused, ErrAnchoredInspection) {
		// Everything that is left was trimmed, or a cut frame follows directly.
		return nil, anchoredEnd(ctx, backend, stream, limits)
	}
	if refused == nil && seen.Torn == nil {
		return nil, nil
	}
	s, err := newOriginSource(backend, stream, limits)
	if err != nil {
		return nil, err
	}
	if refused == nil {
		if err := surelyCutOff(ctx, backend, limits, *seen.Torn, nil); err != nil {
			return nil, fmt.Errorf("its last frame %d is not set aside: %w", seen.Torn.Sequence, err)
		}
		out := &OwnCutEnd{CutEnd: CutEnd{TornTail: *seen.Torn, Path: TornEvidencePath(*seen.Torn)}, Name: originName(seen.Torn.Sequence), Last: seen.Last}
		out.Bytes, err = s.readFile(ctx, out.Name, 0, record.MaxFrame)
		return out, err
	}
	end, name, err := findCutSeal(ctx, backend, stream, limits, nil, progress)
	if err != nil {
		return nil, fmt.Errorf("%w; its last %w", refused, err)
	}
	if end == nil {
		return nil, refused
	}
	out := &OwnCutEnd{CutEnd: *end, Name: name}
	if out.Bytes, err = s.readFile(ctx, name, 0, originSealSize-1); err != nil {
		return nil, err
	}
	data, err := s.readFrame(ctx, end.Sequence-1)
	if err != nil {
		return nil, err
	}
	last, err := record.NormalReference(data)
	out.Last = &last
	return out, err
}

// OpenCutOwn opens an own stream that FindOwnCutEnd finds cut, up to its last whole frame,
// and leaves the end in place, frame or seal. It is for sending what is whole: like every
// open it syncs, but it writes nothing, and the result refuses each new frame, because the end
// has the place of the next file. The end is nil, without a source, if the stream has none.
func OpenCutOwn(ctx context.Context, backend Backend, stream record.OriginStream, limits OriginLimits) (*OriginSource, *OwnCutEnd, error) {
	end, err := FindOwnCutEnd(ctx, backend, stream, limits)
	if err != nil || end == nil {
		return nil, nil, err
	}
	s, err := OpenRollingOriginSource(ctx, withoutFile{Backend: backend, dir: OriginDirectory(stream), name: end.Name}, stream, limits)
	if err != nil {
		return nil, nil, err
	}
	return s, end, nil
}

// anchoredEnd refuses a stream whose retained part is a cut frame alone. The frame before
// it was trimmed, so nothing here shows what the cut one had to follow.
func anchoredEnd(ctx context.Context, backend Backend, stream record.OriginStream, limits OriginLimits) error {
	s, err := newOriginSource(backend, stream, limits)
	if err != nil {
		return err
	}
	layout, err := s.discover(ctx)
	if err != nil {
		return err
	}
	p, err := s.plan(ctx, layout, false)
	if err != nil || layout.highFrame < p.first {
		return err
	}
	return fmt.Errorf("the cut frame %d follows a trimmed one: %w", layout.highFrame, ErrAnchoredInspection)
}

// SetOwnCutEndAside moves the end that FindOwnCutEnd found unchanged to its Path, after
// note is durable beside it as noteName. It looks again first, and refuses another end
// than want. Afterwards the stream opens and ends with its last whole frame. A run that
// ended anywhere before that is repeated from the look on.
func SetOwnCutEndAside(ctx context.Context, backend Backend, limits OriginLimits, want OwnCutEnd, noteName string, note []byte) error {
	stream := want.Stream
	now, err := FindOwnCutEnd(ctx, backend, stream, limits)
	if err != nil {
		return err
	}
	if now == nil || now.CutEnd != want.CutEnd || now.Name != want.Name {
		return fmt.Errorf("%w: the end of the stream is another one than before", ErrTornRefused)
	}
	if err := mkdirPrivate(ctx, backend, TornEvidenceDirectory(stream), ErrTornRefused); err != nil {
		return err
	}
	if err := syncTornEvidence(ctx, backend, stream); err != nil {
		return err
	}
	if err := keepEvidence(ctx, backend, noteName, note, nil); err != nil {
		return err
	}
	if err := moveAside(ctx, backend, stream, want.Name, want.Path, want.TornTail, true); err != nil {
		return err
	}
	_, err = goOnAt(ctx, backend, stream, limits, want.Sequence)
	return err
}

// SyncOwnCutEnd makes the names of stream and of what was set aside from it durable. An
// earlier run may have died between its move and these syncs.
func SyncOwnCutEnd(ctx context.Context, backend Backend, stream record.OriginStream) error {
	if err := syncTornEvidence(ctx, backend, stream); err != nil {
		return err
	}
	return backend.SyncDir(ctx, OriginDirectory(stream))
}
