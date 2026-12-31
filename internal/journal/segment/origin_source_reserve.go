package segment

import (
	"context"
	"fmt"
	"math"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// The room that keeps a trimmed stream able to finish and to be trimmed
// (task ib5; docs/spec/Checkpoints-W3-cleanup.md, "Room"). With ReserveRelease
// the source holds back four rooms: one frame for everything an open slot
// still owes (origin_source_slots.go), the later records of a snapshot set
// (origin_source_sets.go), the frames of a trim's releases, and receiver
// checkpoints (origin_source_ckroom.go).

const (
	// releaseRoomFrames release frames always fit behind new work: a trim
	// writes one, and another one only when its checkpoint or prefix moved on.
	releaseRoomFrames = 16
	// ReleaseRoomBytes is at least the size of one SourceRelease frame.
	ReleaseRoomBytes = 1024
	// SlotFrameOverhead is what a slot's later frame can be larger than the
	// grant, or the fragment that encloses it: refs, slots and volume IDs.
	SlotFrameOverhead = 4096
)

// ErrNoRoom refuses a frame, or the announcement of one, before anything is
// written: the source, its next position and its files are as before.
var ErrNoRoom = fmt.Errorf("origin source: no room for the frame, nothing written: %w", ErrLimit)

// ReserveRelease makes every later append keep the room that open slots and a
// trim's release frames need, else it refuses with ErrNoRoom. The class of a
// frame comes from its kind and the grant it names, never from the caller:
//
//   - a frame that an open slot or snapshot set owes is always taken: its room
//     was counted when the slot or the set opened;
//   - another frame that finishes something leaves what open slots and sets are
//     owed, the checkpoint room and one release frame;
//   - every other frame leaves that and releaseRoomFrames release frames, or
//     as many as one instance holds. A grant and the REQUESTED of a snapshot
//     set count all their later frames. Only
//     the first frame of the stream leaves no checkpoint room;
//   - a receiver checkpoint refused so may still use the room of its stream, or
//     the spare one of its peer (checkpointRoom). Both are held for each of
//     peers from the start on, before that has a checkpoint here; see
//     ExpectPeers and ExpectCopies.
//
// It reads the retained stream to count the slots that are already open. In a
// stream that has no room for them it still turns on, and Reserve reports
// Short. It lasts for the lifetime of s, a Reopen included, and is off by
// default. A source is refused with ErrLimit when it could stay full for good:
// one whose instances are too few or too small for the release frames and the
// checkpoints of peers, so that new work stops before the first instance is
// sealed; and one whose instances do not hold two release frames, where each
// release seals the one before and so needs yet another.
func (s *OriginSource) ReserveRelease(ctx context.Context, peers []record.UUID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	listed := peerSet(s.stream.Origin, peers)
	if s.limit.Segments < 2 || s.limit.Bytes < 2*ReleaseRoomBytes || !s.holdsCheckpoints(2*len(listed), len(listed)) {
		return ErrLimit
	}
	slots, foreign, sets := map[record.NormalRef]openSlot{}, map[record.OriginStream]foreignStream{}, map[record.UUID]openSet{}
	for n := s.first; n < s.next; n++ {
		data, err := s.readFrame(ctx, n)
		if err != nil {
			return err
		}
		f, err := classify(s.stream, data)
		if err != nil {
			return err
		}
		f.note(slots)
		f.noteSet(sets)
		if c, ok := s.covers(f); ok {
			foreign[c] = foreignStream{last: n}
		}
	}
	s.slots, s.sets, s.foreign, s.peers, s.reserve = slots, sets, foreign, listed, true
	s.spareUsed = map[record.UUID]int{}
	s.addCopies()
	return nil
}

// ExpectGrants announces that n grants of another node's sequencer, whose
// fragments are not in the stream yet, may still arrive. Their slots are
// counted as open; a fragment that arrives takes one of them. A larger n that
// does not fit is refused with ErrNoRoom and changes nothing. Without
// ReserveRelease it only remembers n.
func (s *OriginSource) ExpectGrants(n int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.reserve && n > s.expected {
		before := s.expected
		s.expected = n
		if !s.owed().and(s.releaseRoom()).and(s.checkpointRoom(slotFrame{})).fits(s, s.sealFiles(), s.next-s.openFirst, s.openBytes) {
			s.expected = before
			if s.err != nil {
				return s.err
			}
			return ErrNoRoom
		}
	}
	s.expected = n
	return nil
}

// Admits returns ErrNoRoom when Append would refuse the frame for want of
// room, so a caller can ask before it sends or stages anything. It answers for
// the present state; only other appends can change that. A source that refuses
// every append, after a torn one, returns that error instead: no trim helps.
func (s *OriginSource) Admits(data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	if _, err := s.admit(data, false); err != nil {
		return err
	}
	if size := int64(len(data)); !s.fitsOpen(size) && !s.canRoll(size) {
		return ErrNoRoom
	}
	return nil
}

// ReserveState describes the reserve. Open counts the open slots, announced
// ones included, Sets the snapshot sets that may still write here, and Owed the
// frames both still need. A set that is captured or aborted keeps the room of
// its releases until a DISCARD or RETIRE. Full means that a small
// frame of new work would be refused now. Short means that the open slots and
// one release frame do not fit, which only a stream that was already that full
// when the reserve was turned on can report: it needs more instances, or a
// lifetime without retention to finish. TooSmall means that the limits do not
// always leave room for a grant of SlotFrameOverhead bytes, however much is
// trimmed; a larger grant, or an announced one, can need more. Withheld is the
// number of frames that new work can never use, never 0 while the reserve is
// on. Checkpoints is the number of receiver checkpoints held back on top: for
// Peers origins that the caller named, for Earlier streams they have beyond one
// each, those of earlier journals, and for Unlisted streams of other origins:
// one that left, or a set of peers that is out of date. UsedUp is the number of
// rooms with nothing left: further checkpoints of those streams wait for a trim
// of this one. StreamsLeft is how many more streams, such as the next journals
// of peers that restart, have room before NoCheckpoints; 0 while the peers are
// unknown.
//
// These states refuse all new work (Full) and do not end by a trim alone.
// PeersUnknown: nobody named the peers yet. NoCheckpoints: the limits are too
// small for the checkpoints of that many streams, so the stream might never be
// trimmed again; it needs a higher bound. TooManyJournals: so it is, and with
// one stream per peer they would do. Spent: not even one more checkpoint fits
// before the last release frame, which takes many restarts of a full node
// without a trim between them. It ends when the other nodes discharge this
// stream's release; when they are Spent too, only a higher bound helps.
type ReserveState struct {
	Open, Sets, Owed      int
	Full, Short, TooSmall bool
	Withheld              uint64
	Checkpoints           int
	Peers, Unlisted       int
	Earlier, UsedUp       int
	StreamsLeft           int
	PeersUnknown          bool
	NoCheckpoints         bool
	TooManyJournals       bool
	Spent                 bool
}

// Reserve returns the state of the reserve; zero while it is off.
func (s *OriginSource) Reserve() ReserveState {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.reserve {
		return ReserveState{}
	}
	owed, checkpoints := s.owed(), s.checkpointRoom(slotFrame{})
	room := s.releaseRoom().and(checkpoints)
	seals, count, used := s.sealFiles(), s.next-s.openFirst, s.openBytes
	// After every trim the open instance is left, at most full, with nothing
	// owed. A grant needs its own frame and four larger ones behind it.
	grant := demand{5, 9 * SlotFrameOverhead, 2 * SlotFrameOverhead}.and(room)
	fits, earlier := s.holds(slotFrame{}, 0), s.earlier()
	return ReserveState{Open: len(s.slots) + s.expected, Sets: len(s.sets), Owed: owed.frames, Full: s.closed(slotFrame{}) || !s.takes(ReleaseRoomBytes, owed.and(room)),
		Short:    !owed.and(releaseFrames(1)).fits(s, seals, count, used),
		TooSmall: 1+grant.fresh(s.limit) > uint64(s.instances), Withheld: s.withheld(),
		Checkpoints: checkpoints.frames, Peers: len(s.peers), Unlisted: s.unlisted(), PeersUnknown: s.peers == nil,
		Earlier: earlier, UsedUp: s.usedUp(), StreamsLeft: s.streamsLeft(),
		NoCheckpoints: !fits, TooManyJournals: !fits && s.holds(slotFrame{}, -earlier), Spent: !s.leavesRelease(CheckpointRoomBytes)}
}

// withheld is how many frames of the last instance new work never gets.
func (s *OriginSource) withheld() uint64 {
	if room := s.releaseRoom(); room.frames < s.limit.Segments && room.bytes < s.limit.Bytes {
		return uint64(room.frames)
	}
	return uint64(s.limit.Segments)
}

// admit classifies one next frame and refuses it when it would take room that
// is held back. spooled is a trim's own frame.
func (s *OriginSource) admit(data []byte, spooled bool) (slotFrame, error) {
	if !s.reserve {
		return slotFrame{}, nil
	}
	f, err := classify(s.stream, data)
	if err != nil {
		return f, err
	}
	if s.counted(f) {
		return f, nil
	}
	keep, closed := s.owed(), f.setStep.begins().demand().largest > s.limit.Bytes
	switch {
	case spooled:
		// A release frees an instance, so a stream that is Short takes it.
		if !keep.fits(s, s.sealFiles(), s.next-s.openFirst, s.openBytes) {
			return f, nil
		}
	case f.finishes:
		keep = keep.and(f.opened()).and(s.checkpointRoom(f)).and(releaseFrames(1))
	case f.ref.Sequence == 1:
		// Whoever opens a stream needs this frame to write anything else, also
		// the checkpoints that other nodes wait for. The checkpoint room may be
		// larger than the whole stream when there are too many copies.
		keep = keep.and(f.opened()).and(releaseFrames(1))
	default:
		keep, closed = keep.and(f.opened()).and(s.checkpointRoom(f)).and(s.releaseRoom()), closed || s.closed(f)
	}
	if closed || !s.takes(int64(len(data)), keep) {
		if f.heldBack = s.takesCheckpoint(f); !f.heldBack {
			return f, ErrNoRoom
		}
	}
	return f, nil
}

// takes reports whether keep still fits after a frame of size bytes.
func (s *OriginSource) takes(size int64, keep demand) bool {
	seals, count, used := s.sealFiles(), s.next-s.openFirst, s.openBytes
	if !s.fitsOpen(size) {
		if !s.canRoll(size) {
			return false
		}
		seals, count, used = seals+1, 0, 0
	}
	return keep.fits(s, seals, count+1, used+size)
}

// releaseRoom is the room new work leaves for release frames.
func (s *OriginSource) releaseRoom() demand {
	return releaseFrames(max(1, min(releaseRoomFrames, s.limit.Segments, int(min(s.limit.Bytes/ReleaseRoomBytes, math.MaxInt32)))))
}

func releaseFrames(n int) demand { return demand{n, int64(n) * ReleaseRoomBytes, ReleaseRoomBytes} }

// demand is a set of frames still to come, in any order and of any size up to
// a bound each: their number, the sum of the bounds and the largest one.
type demand struct {
	frames         int
	bytes, largest int64
}

func (d demand) and(o demand) demand {
	return demand{d.frames + o.frames, d.bytes + o.bytes, max(d.largest, o.largest)}
}

// fits reports whether d fits a stream with seals seal files and count frames
// of used bytes in the open instance. Either the frames behind that instance's
// content, or all of them from a fresh instance on, need no more instances
// than there are. It stays true when a frame of d is written and taken off d:
// a frame that rolls lowers rolls by at least one, any other never raises it.
func (d demand) fits(s *OriginSource, seals int, count uint64, used int64) bool {
	left := uint64(max(0, s.instances-seals-1))
	return seals < s.instances && (d.rolls(s.limit, count, used) <= left || d.frames > 0 && d.fresh(s.limit) <= left)
}

// fresh bounds the instances d needs from an empty one on.
func (d demand) fresh(l Limits) uint64 { return min(1+d.rolls(l, 0, 0), uint64(d.frames)) }

// rolls bounds how often d's frames roll into a new instance. An instance is
// left when it holds Segments frames, or when the next frame does not fit, so
// that it holds more than Bytes minus the largest frame.
func (d demand) rolls(l Limits, count uint64, used int64) uint64 {
	n := uint64(d.frames)
	if n == 0 || count+n <= uint64(l.Segments) && used+d.bytes <= l.Bytes {
		return 0
	}
	if d.largest >= l.Bytes {
		return n
	}
	return min(n, (count+n-1)/uint64(l.Segments)+uint64((used+d.bytes-1)/(l.Bytes-d.largest)))
}

// fitsOpen reports whether the open instance takes size more bytes.
func (s *OriginSource) fitsOpen(size int64) bool {
	return s.next-s.openFirst < uint64(s.limit.Segments) && size <= s.limit.Bytes-s.openBytes
}

// canRoll reports whether a frame of size bytes may seal the open instance and
// begin the next one.
func (s *OriginSource) canRoll(size int64) bool {
	return s.next != s.openFirst && s.sealFiles()+1 < s.instances && size <= s.limit.Bytes
}

// rollsEarly reports whether the frame f of size bytes goes into a new instance only as OriginLimits.Roll asks for it. That uses
// an instance up which the room held back may count on, so it is so only while more than half of them are left and
// everything that is held back fits behind the frame, with what it opens. One that has more already goes on until it is full,
// so that the size of an instance says whether it was left early (sealDue).
func (s *OriginSource) rollsEarly(f slotFrame, size int64) bool {
	if s.roll == 0 || s.next == s.openFirst || size <= s.roll-s.openBytes || s.openBytes > s.roll || !s.canRoll(size) || s.sealFiles()+1 > s.instances/2 {
		return false
	}
	return !s.reserve || s.owed().and(f.opened()).and(s.checkpointRoom(f)).and(s.releaseRoom()).fits(s, s.sealFiles()+1, 1, size)
}

// sealFiles counts the seal files in the directory. Every one counts against
// the instance bound, as it does on open: also the one of a partly unlinked
// instance (Remnant).
func (s *OriginSource) sealFiles() int {
	n := len(s.lower) + len(s.sealed)
	if s.partial {
		n++
	}
	return n
}
