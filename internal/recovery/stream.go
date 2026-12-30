package recovery

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Frame is one verified complete frame of an origin stream.
type Frame struct {
	Ref    record.NormalRef
	Raw    []byte
	Record record.NormalRecord
}

// Scan is the read-only LOCAL_VERIFY result of one origin stream: the
// segment inspection (verified prefix and torn evidence) and the decoded
// frames 1..VerifiedThrough. With a Floor, Frames are only those above it, and Below has the
// SHA-256 of each one up to it.
type Scan struct {
	Stream     record.OriginStream
	Inspection segment.OriginInspection
	Frames     []Frame
	Floor      *record.ReportFloor
	Below      []record.Hash
}

// ErrBelowFloor says that the frames of a stream up to the sequencer's floor are not those
// that the sequencer has. Something is lost or changed.
var ErrBelowFloor = errors.New("recovery: the journal differs from what the sequencer's own copy of it has")

// ScanStream inspects a stream with segment.InspectOriginSource and reads its
// verified prefix without syncing, renaming or writing anything. The frame
// files are read by the OriginSource naming (s<seq20>.hfsn in
// segment.OriginDirectory), and the last one must be the inspection's Last.
func ScanStream(ctx context.Context, backend segment.Backend, stream record.OriginStream, limits segment.OriginLimits) (Scan, error) {
	return ScanStreamAbove(ctx, backend, stream, limits, nil)
}

// ScanStreamAbove is ScanStream for a report that starts at floor (Takeover part 20). It reads
// every frame, holds those up to the floor to it, and returns those above.
func ScanStreamAbove(ctx context.Context, backend segment.Backend, stream record.OriginStream, limits segment.OriginLimits, floor *record.ReportFloor) (Scan, error) {
	in, err := segment.InspectOriginSource(ctx, backend, stream, limits)
	if err != nil {
		return Scan{}, err
	}
	s := Scan{Stream: stream, Inspection: in, Floor: floor}
	if floor != nil && in.VerifiedThrough <= floor.Through {
		return Scan{}, fmt.Errorf("%w: it ends at frame %d, and must go on behind %d", ErrBelowFloor, in.VerifiedThrough, floor.Through)
	}
	for n := uint64(1); n <= in.VerifiedThrough; n++ {
		raw, err := readFrame(ctx, backend, stream, n)
		if err != nil {
			return Scan{}, err
		}
		if n <= floor.At() {
			s.Below = append(s.Below, sha256.Sum256(raw))
			if n == floor.Through {
				if err := s.checkFloor(raw); err != nil {
					return Scan{}, err
				}
			}
			continue
		}
		r, err := record.DecodeNormal(raw)
		if err != nil {
			return Scan{}, err
		}
		ref, err := record.NormalReference(raw)
		if err != nil {
			return Scan{}, err
		}
		if ref.Stream != stream || ref.Sequence != n {
			return Scan{}, fmt.Errorf("recovery: frame %d names another position: %w", n, segment.ErrCorrupt)
		}
		s.Frames = append(s.Frames, Frame{Ref: ref, Raw: raw, Record: r})
	}
	if in.Last != nil && (len(s.Frames) == 0 || s.Frames[len(s.Frames)-1].Ref != *in.Last) {
		return Scan{}, fmt.Errorf("recovery: verified prefix changed while scanning: %w", segment.ErrCorrupt)
	}
	return s, nil
}

// checkFloor compares what was read up to the floor, whose last frame is raw.
func (s Scan) checkFloor(raw []byte) error {
	ref, err := record.NormalReference(raw)
	if err != nil {
		return err
	}
	if ref != s.Floor.Last || PrefixDigest(s.Below) != s.Floor.Prefix {
		return fmt.Errorf("%w: up to frame %d", ErrBelowFloor, s.Floor.Through)
	}
	return nil
}

func readFrame(ctx context.Context, backend segment.Backend, stream record.OriginStream, n uint64) (_ []byte, retErr error) {
	f, err := backend.Open(ctx, fmt.Sprintf("%s/s%020d.hfsn", segment.OriginDirectory(stream), n), os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	st, ok := f.(vfs.Statter)
	if !ok {
		return nil, errors.New("recovery: origin frame without descriptor metadata")
	}
	info, err := st.Stat(ctx)
	if err != nil {
		return nil, err
	}
	if info.Size <= 0 || info.Size > record.MaxFrame {
		return nil, segment.ErrCorrupt
	}
	b := make([]byte, info.Size)
	if got, err := f.ReadAt(ctx, b, 0); err != nil || got != len(b) {
		return nil, errors.Join(io.ErrUnexpectedEOF, err)
	}
	return b, nil
}

// next is the sequence the successor appends at: after a released torn tail
// it reuses the torn sequence.
func (s Scan) next() uint64 { return s.Inspection.VerifiedThrough + 1 }

// compareStream orders streams like their fixed-width wire encoding.
func compareStream(a, b record.OriginStream) int {
	return cmp.Or(bytes.Compare(a.Cluster[:], b.Cluster[:]), bytes.Compare(a.Volume[:], b.Volume[:]), bytes.Compare(a.Generation[:], b.Generation[:]),
		bytes.Compare(a.Configuration[:], b.Configuration[:]), cmp.Compare(a.Epoch, b.Epoch), bytes.Compare(a.Origin[:], b.Origin[:]), bytes.Compare(a.Journal[:], b.Journal[:]))
}

func compareLaunch(a, b record.Launch) int {
	return cmp.Or(bytes.Compare(a.Node[:], b.Node[:]), bytes.Compare(a.Incarnation[:], b.Incarnation[:]))
}

// compareRef is the canonical set order of NormalRef (wire byte order).
func compareRef(a, b record.NormalRef) int {
	return cmp.Or(compareStream(a.Stream, b.Stream), cmp.Compare(a.Sequence, b.Sequence), compareLaunch(a.Creator, b.Creator),
		cmp.Compare(a.Kind, b.Kind), bytes.Compare(a.SHA256[:], b.SHA256[:]))
}

func compareTorn(a, b record.TornTail) int {
	return cmp.Or(compareStream(a.Stream, b.Stream), cmp.Compare(a.Sequence, b.Sequence), cmp.Compare(a.Length, b.Length), bytes.Compare(a.SHA256[:], b.SHA256[:]))
}
