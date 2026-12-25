package segment

import (
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// The room for a run of the phase engine (r15 slice 4d-4;
// docs/spec/Transactions/06-one-order-joining.md, items 4 and 7). A run may not stop
// between two of its slots, so all its frames have their room here before its first
// grant. It is part of what is owed: only the run's own frames, known by their kind or by
// the phase grant that they name, use it up, and all other work leaves it alone.

// RunRoom bounds the frames of one run in this stream: their number, the sum of their
// bytes and the largest one.
type RunRoom struct {
	Frames         int
	Bytes, Largest int64
}

// ErrNeverFits refuses a run that this stream cannot hold, however much is trimmed.
var ErrNeverFits = errors.New("origin source: a run that this stream can never hold")

// runRoom is what is left of the room of the run that holds it.
type runRoom struct{ demand }

// KeepRun keeps the room for one run until release, which may come more than once. It
// refuses with ErrNoRoom what does not fit now, also beside another run, and with
// ErrNeverFits what no trim will help; then nothing is kept. Without ReserveRelease
// nothing in this stream is held back from anyone, so there is no such room.
func (s *OriginSource) KeepRun(r RunRoom) (release func(), err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	need := demand{r.Frames, r.Bytes, r.Largest}
	switch {
	case s.err != nil:
		return nil, s.err
	case r.Frames < 1 || r.Bytes < 1 || r.Largest < 1 || r.Largest > r.Bytes:
		return nil, fmt.Errorf("origin source: malformed room for a run")
	case !s.reserve:
		return nil, fmt.Errorf("%w: it holds no room back", ErrNeverFits)
	case r.Largest > s.limit.Bytes || need.and(s.freshRoom()).fresh(s.limit) >= uint64(s.instances):
		return nil, ErrNeverFits
	case s.run != nil || s.closed(slotFrame{}) || !s.owed().and(need).and(s.checkpointRoom(slotFrame{})).and(s.releaseRoom()).fits(s, s.sealFiles(), s.next-s.openFirst, s.openBytes):
		return nil, ErrNoRoom
	}
	kept := &runRoom{need}
	s.run = kept
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.run == kept {
			s.run = nil
		}
	}, nil
}

// freshRoom is what new work leaves for others right after a trim. That leaves the open
// instance, so a run has one less than all of them.
func (s *OriginSource) freshRoom() demand {
	return checkpointFrames(s.checkpointRooms(slotFrame{}) * checkpointRoomFrames).and(s.releaseRoom())
}

// Lacks reports that err, of a Read of ref, is for good: ref lies below the first retained
// frame, or a whole other frame has its place.
func (s *OriginSource) Lacks(ref record.NormalRef, err error) bool {
	first, _ := s.bounds()
	return ref.Stream == s.stream && (ref.Sequence < first || errors.Is(err, errOtherFrame))
}

var errOtherFrame = fmt.Errorf("origin source: another frame in this place: %w", ErrCorrupt)

// ofRun reports a frame that belongs to a phase grant, or is one.
func (f slotFrame) ofRun() bool { return phaseKind(f.ref.Kind) || phaseKind(f.grant.Kind) }

func phaseKind(k uint16) bool { return record.TxnSessionKind <= k && k <= record.TxnCompleteKind }

// countedRun reports whether f's room is part of what is held back for the run.
func (s *OriginSource) countedRun(f slotFrame) bool {
	return s.run != nil && f.ofRun() && s.run.frames > 0 && f.size <= min(s.run.bytes, s.run.largest)
}

// noteRun takes a written frame off the room.
func (s *OriginSource) noteRun(f slotFrame) {
	if !s.countedRun(f) {
		return
	}
	s.run.frames--
	s.run.bytes -= f.size
	s.run.largest = min(s.run.largest, s.run.bytes)
	if s.run.frames == 0 {
		s.run.demand = demand{}
	}
}
