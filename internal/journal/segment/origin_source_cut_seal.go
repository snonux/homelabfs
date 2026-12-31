package segment

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// A kill within the write of a seal (task 9d5, U1b). The seal is written after every
// frame of its instance is synced and before the first frame of the next one. So the copy
// then has only whole frames, and nothing in it depends on the seal: its 80 bytes follow
// from the frames, and the next frame writes it again.

// openCutSeal opens a copy that the plain open refused, if surely nothing but the end of
// its last seal is missing. The beginning of the seal is moved unchanged to CutEnd.Path.
// Anything else is refused with the error of the plain open, and nothing is changed.
func openCutSeal(ctx context.Context, backend Backend, stream record.OriginStream, limits OriginLimits, confirmed Confirmed, refused error) (*OriginSource, *CutEnd, error) {
	end, name, err := findCutSeal(ctx, backend, stream, limits, confirmed, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("%w; its last %w", refused, err)
	}
	if end == nil {
		return nil, nil, refused // the plain open named the damage
	}
	if err := moveAside(ctx, backend, stream, name, end.Path, end.TornTail, true); err != nil {
		return nil, nil, fmt.Errorf("%w; its last seal %s is not set aside: %w", refused, name, err)
	}
	s, err := goOnAt(ctx, backend, stream, limits, end.Sequence)
	if err != nil {
		return nil, nil, err
	}
	return s, end, nil
}

// findCutSeal looks, without a change, whether surely nothing but the end of the stream's
// last seal is missing, and returns that end and the seal's file name. No end and no error
// says that the last seal, if there is one, is not short. An error says why a short one is
// not surely cut off.
func findCutSeal(ctx context.Context, backend Backend, stream record.OriginStream, limits OriginLimits, confirmed Confirmed, progress *originProgress) (*CutEnd, string, error) {
	s, err := newOriginSource(backend, stream, limits)
	if err != nil {
		return nil, "", nil
	}
	s.progress = progress
	layout, err := s.discover(ctx)
	if err != nil || len(layout.seals) == 0 {
		return nil, "", nil
	}
	index := layout.seals[len(layout.seals)-1]
	name := originSealName(int(index))
	data, err := s.readFile(ctx, name, 0, originSealSize-1)
	if err != nil {
		return nil, "", nil // whole, or no private file
	}
	if err := s.surelyCutSeal(ctx, layout, data, confirmed); err != nil {
		return nil, "", fmt.Errorf("seal %d is not set aside: %w", index, err)
	}
	end := &CutEnd{TornTail: record.TornTail{Stream: stream, Sequence: s.next, Length: uint64(len(data)), SHA256: sha256.Sum256(data)}, Seal: true}
	end.Path = fmt.Sprintf("%s/x%020d.%x.partial", TornEvidenceDirectory(stream), index, end.SHA256[:])
	return end, name, nil
}

// surelyCutSeal reads the copy without its last seal, of which data is there, and leaves s
// at its end. It refuses unless every frame is whole, they are exactly those that the seal
// would end, that seal was due, and data is its beginning. A frame behind the instance
// means that the seal was whole once: then it is damage. So is a confirmed frame that is
// missing, or another one in its place.
//
// That no frame lies behind the instance is known from s's limits alone (X4). It is exact
// with the limits that the copy was written with: a frame behind did not fit, so the read
// ends there. With larger ones the first frame behind can pass for the instance's last. Then
// a seal that a fault of the disk shortened to its first bytes, before they name the last
// frame, passes for a cut one, and the copy goes on with another seal. No frame suffers. The
// daemon always uses the hard maximum; a key for these limits must think of this first.
// The same is so for an instance that was left early (OriginLimits.Roll), if the frames behind it
// do not take it above that (sealDue).
func (s *OriginSource) surelyCutSeal(ctx context.Context, layout originLayout, data []byte, confirmed Confirmed) error {
	index := layout.seals[len(layout.seals)-1]
	layout.seals = layout.seals[:len(layout.seals)-1]
	p, err := s.plan(ctx, layout, false)
	if err != nil {
		return err
	}
	if p.base+uint64(len(p.top)) != index {
		return fmt.Errorf("%w: it is not the seal of the last instance", ErrNotCutOff)
	}
	if err := s.adopt(ctx, p, layout.highFrame, false); err != nil {
		return err
	}
	if !s.sealDue() {
		return fmt.Errorf("%w: its instance still has room, so no seal was due", ErrNotCutOff)
	}
	if !bytes.HasPrefix(s.openSeal().encode(), data) {
		return fmt.Errorf("%w: it is not the beginning of the seal of frames %d to %d", ErrNotCutOff, s.openFirst, s.next-1)
	}
	return s.holdsAll(ctx, confirmed, s.next, "frames behind it")
}

// sealDue reports whether the next frame can have been the reason for a seal behind the open instance: a seal is written only
// when that frame, whatever its size, does not fit, or takes the instance above OriginLimits.Roll. Whoever looks need not know
// what the writer had for that, as also a node or command without Roll reads its journals: it takes EarlyInstance. An instance with more than
// that was not left early (rollsEarly), but has the frames behind a seal that was whole once.
func (s *OriginSource) sealDue() bool {
	early := int64(EarlyInstance)
	if s.roll > 0 {
		early = min(early, s.roll)
	}
	return s.next != s.openFirst && (!s.fitsOpen(record.MaxFrame) || early-record.MaxFrame < s.openBytes && s.openBytes <= early)
}
