package segment

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The reading half of the torn tail repair (task 9c5,
// docs/design/Torn-tail-repair.md): what stands at the end of an owner journal
// whose last frame is not whole. Nothing here writes; tail_cut.go does.

// ErrNoTornTail: the journal ends with a whole frame, so there is nothing to cut.
var ErrNoTornTail = errors.New("no torn tail")

// errReadOnly is what a readOnly backend answers to every change.
var errReadOnly = errors.New("this run changes nothing")

// TailRefusal is a tail that must not be cut. Condition is its number in the
// design: 5, not the beginning of the next frame; 6, a whole frame inside.
type TailRefusal struct {
	Condition int
	Reason    string
}

func (r *TailRefusal) Error() string { return r.Reason }

// TornEnd is the end of an owner journal with half a frame behind the last
// whole one.
type TornEnd struct {
	Tail
	// Sequence is the one of the torn frame; Last is the whole frame before it.
	Sequence uint64
	Last     record.FrameRef
	// Bytes are the tail, Boundary to Size; Prefix hashes what stays.
	Bytes          []byte
	SHA256, Prefix [32]byte
	segments       []Summary
}

// readOnly refuses every change. Recover may finish an interrupted rotation, and
// a dry run must not.
type readOnly struct{ Backend }

// ReadOnly is backend without the operations that change something.
func ReadOnly(backend Backend) Backend { return readOnly{backend} }

func (r readOnly) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	if flag != os.O_RDONLY {
		return nil, errReadOnly
	}
	return r.Backend.Open(ctx, name, flag, perm)
}
func (readOnly) Rename(context.Context, string, string) error     { return errReadOnly }
func (readOnly) Unlink(context.Context, string) error             { return errReadOnly }
func (readOnly) Mkdir(context.Context, string, fs.FileMode) error { return errReadOnly }
func (readOnly) SyncDir(context.Context, string) error            { return errReadOnly }

// InspectTail reads the journal as a start does and describes its torn end. It
// changes nothing. An error is ErrNoTornTail, a *TailRefusal, or what the start
// itself would say. owner is the incarnation that every frame of the stream has.
func InspectTail(ctx context.Context, backend Backend, stream Stream, owner record.UUID, options RecoveryOptions) (TornEnd, error) {
	var end TornEnd
	if stream.Kind != 1 {
		return end, fmt.Errorf("only an owner stream has a torn tail to repair, not kind %d", stream.Kind)
	}
	backend = ReadOnly(backend)
	options.Repair, options.Failpoint = nil, nil
	r, state, err := recoverStream(ctx, backend, stream, options, nil)
	var torn *TornTail
	switch {
	case err == nil, errors.Is(err, errReadOnly):
		// The second: every frame is whole, and the start would only finish a
		// rotation.
		return end, ErrNoTornTail
	case !errors.As(err, &torn):
		return end, err
	}
	end.Tail, end.Sequence, end.segments = torn.Tail, r.Next, r.Segments
	copy(end.Prefix[:], state.digest.Sum(nil)) // an open segment has no SEAL, so this is every byte before the tail
	if end.Bytes, err = readTail(ctx, backend, end.Tail); err != nil {
		return end, err
	}
	end.SHA256 = sha256.Sum256(end.Bytes)
	open := r.Segments[len(r.Segments)-1].Open
	if err = checkTailHeader(stream, owner, end.Sequence, end.Boundary, open.MaximumBytes, end.Bytes); err != nil {
		return end, err
	}
	if err = checkNoWholeFrame(stream, end.Sequence, end.Bytes); err != nil {
		return end, err
	}
	end.Last, err = end.FrameAt(ctx, backend, end.Sequence-1)
	return end, err
}

func readTail(ctx context.Context, backend Backend, tail Tail) (_ []byte, retErr error) {
	n := tail.Size - tail.Boundary
	if n < 1 || n > record.MaxFrame {
		return nil, fmt.Errorf("a tail of %d bytes: %w", n, ErrLimit)
	}
	f, err := backend.Open(ctx, tail.Name, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	b := make([]byte, n)
	if got, err := f.ReadAt(ctx, b, tail.Boundary); got != len(b) || err != nil && !errors.Is(err, io.EOF) {
		return nil, errors.Join(io.ErrUnexpectedEOF, err)
	}
	return b, nil
}

// tailKinds are the frames a running owner appends to a segment that has its
// OPEN: MUTATION, COMMIT, HANDLE_PIN, HANDLE_RELEASE, RECLAIM and SEAL.
var tailKinds = []uint16{2, 3, 5, 6, 7, tailSeal}

const (
	tailSeal    = 68
	frameHeader = 144
	frameExtra  = 148 // the header and the checksum
	frameMagic  = "HFSJREC\x00"
)

// checkTailHeader is C5: every byte of the tail's header that is there must be
// what frame n of this stream has. Recover looks at a header only when all of it
// is there; below that, any garbage counts as a torn tail for it.
func checkTailHeader(stream Stream, owner record.UUID, n uint64, boundary int64, maximum uint64, tail []byte) error {
	refuse := func(name string, at int) error {
		return &TailRefusal{5, fmt.Sprintf("the %d bytes behind the last whole frame are not the beginning of frame %d: the %s at byte %d is wrong", len(tail), n, name, at)}
	}
	be := binary.BigEndian
	for _, f := range []struct {
		name string
		at   int
		want []byte
	}{
		{"magic", 0, []byte(frameMagic)},
		{"version", 8, []byte{0, 1}},
		{"zero field", 10, make([]byte, 2)},
		{"header length", 12, []byte{0, frameHeader}},
		{"kind", 14, []byte{0}}, // its second byte: below
		{"zero field", 16, make([]byte, 4)},
		{"zero field", 28, make([]byte, 4)},
		{"volume", 32, stream.Volume[:]},
		{"generation", 48, stream.Generation[:]},
		{"configuration", 64, stream.Configuration[:]},
		{"epoch", 80, be.AppendUint64(nil, stream.Epoch)},
		{"sequence", 88, be.AppendUint64(nil, n)},
		{"owner incarnation", 112, owner[:]},
		{"zero field", 140, make([]byte, 4)},
	} {
		if !begins(tail, f.at, f.want) {
			return refuse(f.name, f.at)
		}
	}
	if len(tail) >= 16 && !slices.Contains(tailKinds, be.Uint16(tail[14:])) {
		return refuse("kind", 14)
	}
	if !tailLengths(boundary, maximum, tail) {
		return refuse("frame length", 20)
	}
	return nil
}

// begins tells whether what tail has from at on agrees with want, as far as both go.
func begins(tail []byte, at int, want []byte) bool {
	if len(tail) <= at {
		return true
	}
	return bytes.HasPrefix(want, tail[at:min(len(tail), at+len(want))])
}

// tailLengths checks the two length fields of a torn frame: as far as they are
// there they agree, fit into the segment, and claim more than the tail holds.
func tailLengths(boundary int64, maximum uint64, tail []byte) bool {
	if len(tail) <= 20 {
		return true
	}
	var field [4]byte
	copy(field[:], tail[20:])
	total := binary.BigEndian.Uint32(field[:]) // too small, never too large, if bytes are missing
	if total > record.MaxFrame || uint64(boundary)+uint64(total) > maximum {
		return false
	}
	if len(tail) < 24 {
		return true
	}
	reserve := uint64(sealBytes)
	if len(tail) >= 16 && binary.BigEndian.Uint16(tail[14:]) == tailSeal {
		if total != sealBytes {
			return false
		}
		reserve = 0
	}
	return total >= frameExtra && int64(total) > int64(len(tail)) &&
		uint64(boundary)+uint64(total)+reserve <= maximum &&
		begins(tail, 24, binary.BigEndian.AppendUint32(nil, total-frameExtra))
}

// checkNoWholeFrame is C6: no whole frame of this stream with sequence n or more
// is in the tail. The header has no checksum of its own, so a frame whose two
// length fields are damaged alike looks torn. That is damage, not a missing end:
// it may swallow whole frames behind it, or be a whole frame itself. What the
// owner writes behind a whole frame n begins with the next magic, of which a kill
// can leave any part. So frame n is tried as ending at every magic, at the
// beginning of one at the end of the tail, and at the end itself.
//
// Frames below n are payload: a file may hold a copy of its own journal.
func checkNoWholeFrame(stream Stream, n uint64, tail []byte) error {
	damaged := func(end int) error {
		return &TailRefusal{6, fmt.Sprintf("the first %d of the %d bytes behind the last good frame are frame %d, whole but for its two length fields: it is damaged, not cut off", end, len(tail), n)}
	}
	refuse := func(sequence uint64, at int) error {
		return &TailRefusal{6, fmt.Sprintf("frame %d is whole at byte %d of the %d bytes behind the last good frame: a frame there is damaged, not cut off", sequence, at, len(tail))}
	}
	sums := sumTail(tail)
	for part := range len(frameMagic) {
		if end := len(tail) - part; bytes.HasSuffix(tail, []byte(frameMagic[:part])) && endsAt(sums, end) {
			return damaged(end)
		}
	}
	for at := 1; at < len(tail); at++ {
		next := bytes.Index(tail[at:], []byte(frameMagic))
		if next < 0 {
			return nil
		}
		at += next
		if sequence, ok := wholeFrame(stream, n, sums, at); ok {
			return refuse(sequence, at)
		}
		if endsAt(sums, at) {
			return damaged(at)
		}
	}
	return nil
}

// endsAt tells whether the first end bytes of the tail are a whole frame once both
// length fields say so. The checksum alone decides: checkTailHeader has seen the
// header. It comes from sums, because a file may be full of magics and this runs
// for each of them.
func endsAt(sums tailSums, end int) bool {
	if end < frameExtra {
		return false
	}
	var header [frameHeader]byte
	copy(header[:], sums.tail)
	binary.BigEndian.PutUint32(header[20:], uint32(end))
	binary.BigEndian.PutUint32(header[24:], uint32(end-frameExtra))
	return sums.replaced(header[:], end-4) == binary.BigEndian.Uint32(sums.tail[end-4:])
}

// wholeFrame tells whether a whole frame of stream from sequence n on begins at at.
// The identity comes first: it is cheap. Then the checksum decides, from sums, for a
// file that is full of headers with this identity. record.Decode requires the same
// checksum and more, so this passes over no frame that it would take. It is not asked
// for the rest: a frame with its right checksum that it does not take is no half
// frame either, and a file full of those would make it read the tail for each.
func wholeFrame(stream Stream, n uint64, sums tailSums, at int) (uint64, bool) {
	b := sums.tail[at:]
	if len(b) < frameExtra {
		return 0, false
	}
	sequence := binary.BigEndian.Uint64(b[88:])
	total := int64(binary.BigEndian.Uint32(b[20:]))
	if sequence < n || total < frameExtra || total > int64(len(b)) {
		return 0, false
	}
	if !begins(b, 32, slices.Concat(stream.Volume[:], stream.Generation[:], stream.Configuration[:], binary.BigEndian.AppendUint64(nil, stream.Epoch))) {
		return 0, false
	}
	return sequence, sums.between(at, at+int(total)-4) == binary.BigEndian.Uint32(b[total-4:])
}

// FrameAt is the exact reference of the whole frame with that sequence.
func (e TornEnd) FrameAt(ctx context.Context, backend Backend, sequence uint64) (_ record.FrameRef, retErr error) {
	missing := fmt.Errorf("frame %d is not among the whole frames of the journal", sequence)
	i := slices.IndexFunc(e.segments, func(s Summary) bool { return s.Open.First <= sequence && sequence <= s.Last })
	if i < 0 {
		return record.FrameRef{}, missing
	}
	s := e.segments[i]
	size := s.Size
	if s.Name == e.Name {
		size = e.Boundary
	}
	f, err := backend.Open(ctx, s.Name, os.O_RDONLY, 0)
	if err != nil {
		return record.FrameRef{}, err
	}
	defer func() { retErr = errors.Join(retErr, f.Close()) }()
	window := newScanWindow(f, size)
	for at := int64(0); at < size; {
		data, r, err := readFrame(ctx, window, at, size)
		if err != nil {
			return record.FrameRef{}, fmt.Errorf("%s at %d: %w", s.Name, at, err)
		}
		if r.Header.Sequence == sequence {
			if _, seal := r.Payload.(record.SegmentSeal); seal {
				return record.SealReference(r, data, s.Open)
			}
			return record.ReferenceTo(r, data)
		}
		at += int64(len(data))
	}
	return record.FrameRef{}, missing
}
