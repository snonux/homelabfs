package closure

import (
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Read is a stream that was read frame by frame (task 9d5, slice 6c4b). A manifest needs
// of a stream its first and last position, and the bytes only of the frames that belong to
// its own slots and of the grants after K. So the memory of a capture need not grow with
// the history. A frame that is not kept and is needed after all fails the capture, as one
// that is on no disk.
type Read struct {
	count uint64
	last  record.NormalRef
	kept  []keptFrame // in stream order
	// phase is the first phase grant of a transaction that was read, kept or not.
	phase *record.NormalRef
}

type keptFrame struct {
	sequence uint64
	raw      []byte
}

// Before is what Take has after the frames from anchor to last, for a caller that read them
// earlier and keeps none: no manifest over this stream may need one of them. phase is the
// first phase grant among them.
func Before(anchor uint64, last record.NormalRef, phase *record.NormalRef) *Read {
	return &Read{count: last.Sequence - anchor + 1, last: last, phase: phase}
}

// Phase is the first phase grant of a transaction that was read, or nil.
func (r *Read) Phase() *record.NormalRef { return r.phase }

// Take enters the next frame of a stream that is read. ref is the frame's, made from raw
// by whoever read it, such as the journal's cursor. keep says that a manifest needs raw.
func (s *Stream) Take(ref record.NormalRef, raw []byte, keep bool) error {
	if s.Read == nil {
		s.Read = &Read{}
	}
	if ref.Stream != s.Stream || ref.Sequence != s.Anchor+s.Read.count {
		return s.gap(s.Anchor + s.Read.count)
	}
	s.Read.count++
	s.Read.last = ref
	if txnRange(ref.Kind) && s.Read.phase == nil {
		s.Read.phase = &ref
	}
	if keep {
		s.Read.kept = append(s.Read.kept, keptFrame{ref.Sequence, raw})
	}
	return nil
}

// Through is the sequence of the last frame, or the one before Anchor without any.
func (s Stream) Through() uint64 {
	n := uint64(len(s.Frames))
	if s.Read != nil {
		n += s.Read.count
	}
	return s.Anchor - 1 + n
}

// each hands every frame that is in memory to do, in the order of the stream, with its
// reference made from the bytes. It refuses one that is not at its place.
func (s Stream) each(do func(record.NormalRef, []byte) error) error {
	at := func(sequence uint64, raw []byte) error {
		ref, err := record.NormalReference(raw)
		if err != nil {
			return err
		}
		if ref.Stream != s.Stream || ref.Sequence != sequence {
			return s.gap(sequence)
		}
		return do(ref, raw)
	}
	if s.Read != nil && len(s.Frames) > 0 {
		return fmt.Errorf("closure capture: origin %s has frames twice", s.Stream.Origin)
	}
	for i, raw := range s.Frames {
		if err := at(s.Anchor+uint64(i), raw); err != nil {
			return err
		}
	}
	if s.Read == nil {
		return nil
	}
	for _, f := range s.Read.kept {
		if err := at(f.sequence, f.raw); err != nil {
			return err
		}
	}
	return nil
}

func (s Stream) gap(sequence uint64) error {
	return fmt.Errorf("closure capture: frame %d of origin %s is not contiguous", sequence, s.Stream.Origin)
}
