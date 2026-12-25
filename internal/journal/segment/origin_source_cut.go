package segment

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Where the fixed fields of a normal frame lie (record.EncodeNormal): the two length
// fields of the envelope, then the stream and the sequence of the creator header.
const (
	frameLengthAt   = 16
	frameBodyAt     = 24
	frameSequenceAt = frameBodyAt + 6*16 + 8
	frameIdentityTo = frameSequenceAt + 8
	frameOverhead   = 28
	frameSmallest   = 200
)

// ErrNotCutOff says why a last file that looks cut off may not be set aside.
var ErrNotCutOff = errors.New("the last file may be more than a write that a kill cut off")

// Confirmed returns the frames up to which the caller's own durable words cover a copy, one
// for each word that there is. An error says that a word cannot be read. OpenCutCopy asks
// only once the end of a copy looks cut off in every other way.
type Confirmed func(context.Context) ([]record.NormalRef, error)

// CutEnd is what a cut write left at the end of a copy: the beginning of the frame
// Sequence, or with Seal that of the seal which had to be there before that frame. The
// copy goes on with the frame Sequence. Path is where the bytes were moved to.
type CutEnd struct {
	record.TornTail
	Seal bool
	Path string
}

// OpenCutCopy opens the copy of a stream like OpenRollingOriginSource, also when a kill
// or a power cut within its last write left only the beginning of that frame or seal
// (task 9d5, finding U1; the conditions are those of docs/design/Torn-tail-repair.md).
// The beginning is moved unchanged to CutEnd.Path, and the copy ends at the last whole
// frame, checked and synced anew. The result names what was moved; nil: nothing.
//
// It is for a copy only: a frame of it is confirmed after file and directory are synced,
// so what a kill cuts off was confirmed to nobody, and the origin still has it. A fault of
// the disk after the sync can look the same ("Limits" in docs/design/Core-client-release.md).
// confirmed is nil if there is no such word. A cut frame at or before a confirmed one is
// damage, and so is another frame in the place of a confirmed one. If only the first of the
// two is in the way, the error is also ErrCutConfirmed.
//
// Whatever is not surely such an end is refused with the error of the plain open, and
// nothing is changed.
func OpenCutCopy(ctx context.Context, backend Backend, stream record.OriginStream, limits OriginLimits, confirmed Confirmed) (*OriginSource, *CutEnd, error) {
	// An earlier lifetime may have died between its move and the syncs after it.
	if err := syncTornEvidence(ctx, backend, stream); err != nil {
		return nil, nil, err
	}
	s, refused := OpenRollingOriginSource(ctx, backend, stream, limits)
	if refused == nil {
		return s, nil, nil
	}
	seen, err := InspectOriginSource(ctx, backend, stream, limits)
	if err != nil || seen.Torn == nil {
		return openCutSeal(ctx, backend, stream, limits, confirmed, refused)
	}
	s, err = ReleaseOriginTornTail(ctx, backend, stream, TornRelease{Limits: limits, Sealed: *seen.Torn, Repeated: true,
		Authorize: func(ctx context.Context, torn record.TornTail) error {
			return surelyCutOff(ctx, backend, limits, torn, confirmed)
		}})
	if err != nil {
		return nil, nil, fmt.Errorf("%w; its last frame %d is not set aside: %w", refused, seen.Torn.Sequence, err)
	}
	return s, &CutEnd{TornTail: *seen.Torn, Path: TornEvidencePath(*seen.Torn)}, nil
}

// surelyCutOff refuses a cut frame that somebody was told of, or whose bytes are not the
// beginning of the stream's next frame.
func surelyCutOff(ctx context.Context, backend Backend, limits OriginLimits, torn record.TornTail, confirmed Confirmed) error {
	s, err := newOriginSource(backend, torn.Stream, limits)
	if err != nil {
		return err
	}
	data, err := s.readFile(ctx, originName(torn.Sequence), 0, record.MaxFrame)
	if err != nil {
		return err
	}
	if err := s.beginsFrame(data, torn.Sequence); err != nil {
		return err
	}
	return s.holdsAll(ctx, confirmed, torn.Sequence, "it")
}

// holdsAll wants every confirmed frame to be there, before the frame next. what is cut off
// at or behind next, for the error.
func (s *OriginSource) holdsAll(ctx context.Context, confirmed Confirmed, next uint64, what string) error {
	if confirmed == nil {
		return nil
	}
	refs, err := confirmed(ctx)
	if err != nil {
		return fmt.Errorf("%w: what this node confirmed is not known: %w", ErrNotCutOff, err)
	}
	var behind error // the word of a frame that is there decides first: it can show damage
	for _, ref := range refs {
		if ref.Sequence >= next {
			behind = fmt.Errorf("%w: %w: this node confirmed %s, up to frame %d", ErrNotCutOff, ErrCutConfirmed, what, ref.Sequence)
			continue
		}
		if err := s.holdsConfirmed(ctx, ref); err != nil {
			return err
		}
	}
	return behind
}

// holdsConfirmed reads the confirmed frame. If it is not there, that is no proof either.
func (s *OriginSource) holdsConfirmed(ctx context.Context, confirmed record.NormalRef) error {
	data, err := s.readFrame(ctx, confirmed.Sequence)
	if err != nil {
		return err
	}
	ref, err := record.NormalReference(data)
	if err != nil {
		return err
	}
	if ref != confirmed {
		return fmt.Errorf("%w: frame %d before it is not the one that this node confirmed", ErrNotCutOff, confirmed.Sequence)
	}
	return nil
}

// beginsFrame checks every byte of data that can be known: the version, the stream and
// the sequence. The header has no checksum of its own, so it also asks whether data is a
// whole frame whose length fields alone went bad. partialNormalFrame has checked the
// magic, and that the frame says it is longer than data.
func (s *OriginSource) beginsFrame(data []byte, n uint64) error {
	whole, err := record.EncodeNormal(s.probe())
	if err != nil {
		return err
	}
	binary.BigEndian.PutUint64(whole[frameSequenceAt:], n)
	const versionAt, versionTo = 8, 10
	for _, part := range [][2]int{{versionAt, versionTo}, {frameBodyAt, frameIdentityTo}} {
		from, to := min(part[0], len(data)), min(part[1], len(data))
		if !bytes.Equal(data[from:to], whole[from:to]) {
			return fmt.Errorf("%w: it is not the beginning of frame %d of this stream", ErrNotCutOff, n)
		}
	}
	if len(data) < frameSmallest {
		return nil
	}
	mended := bytes.Clone(data)
	binary.BigEndian.PutUint32(mended[frameLengthAt:], uint32(len(data)))
	binary.BigEndian.PutUint32(mended[frameLengthAt+4:], uint32(len(data)-frameOverhead))
	if _, err := record.DecodeNormal(mended); err == nil {
		return fmt.Errorf("%w: frame %d is whole, only its length is wrong", ErrNotCutOff, n)
	}
	return nil
}

// syncTornEvidence makes the names on the way to stream's set-aside frames durable, from
// the top down. Most copies have none, and then it only looks.
func syncTornEvidence(ctx context.Context, backend Backend, stream record.OriginStream) error {
	parts := strings.Split(TornEvidenceDirectory(stream), "/")
	if _, err := backend.Stat(ctx, strings.Join(parts[:2], "/")); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	for i := range parts {
		err := backend.SyncDir(ctx, strings.Join(parts[:i+1], "/"))
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
	}
	return nil
}
