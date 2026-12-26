package segment

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"io"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
	"git.buetow.org/homelabfs/internal/workstats"
)

type frameReader interface {
	ReadAt(context.Context, []byte, int64) (int, error)
}

type scanState struct {
	digest hash.Hash
	count  uint64
	last   uint64
	offset int64
}

type segmentName struct {
	base        string
	first, last uint64
	open        bool
	size        int64
}

// Recover verifies the entire bounded retained suffix before repairing a tail
// or completing publication of a sealed open-name file. The caller must exclude
// all mutations, including other backend instances, for this operation and the
// subsequent writer/reader lifetime. The stream directory must already exist.
func Recover(ctx context.Context, backend Backend, stream Stream, options RecoveryOptions) (Recovery, error) {
	r, _, err := recoverStream(ctx, backend, stream, options, nil)
	return r, err
}

// firstSequence is that of the first retained frame.
func firstSequence(stream Stream, previous *record.FrameRef) (uint64, error) {
	if !stream.valid() {
		return 1, fmt.Errorf("invalid stream")
	}
	if previous == nil {
		return 1, nil
	}
	if !stream.referenceMatches(*previous) || previous.Position.Sequence == 0 || previous.Position.Sequence == math.MaxUint64 {
		return 1, fmt.Errorf("invalid predecessor anchor")
	}
	return previous.Position.Sequence + 1, nil
}

// recoverStream is Recover. A visit gets each frame once it is verified, and so before the rest
// of the stream is: see ReadVerified, which bounds what may be done with it.
func recoverStream(ctx context.Context, backend Backend, stream Stream, options RecoveryOptions, visit func(Entry)) (Recovery, scanState, error) {
	r := Recovery{Stream: stream}
	var state scanState
	var err error
	if r.Next, err = firstSequence(stream, options.PreviousSeal); err != nil {
		return r, state, err
	}
	previous := options.PreviousSeal
	names, err := discover(ctx, backend, stream.Directory(), options.Limits)
	if err != nil {
		return r, state, err
	}
	names, leftovers, err := retained(names, options)
	if err != nil {
		return r, state, err
	}
	r.leftovers = make(map[uint64]int64, len(leftovers))
	for _, n := range leftovers {
		r.leftovers[n.first] = n.size
	}
	var tail *Tail
	identities := make(map[record.UUID]struct{}, len(names))
	for i, name := range names {
		if name.first == r.Next && name.open && i == len(names)-1 && i > 0 && previous != nil {
			// Task b65 (a65 F2): the writer died in a rotation after it
			// created the next segment file and before its OPEN was in it.
			abandoned, err := abandonedOpen(ctx, backend, stream, name, r.Next)
			if err != nil {
				return r, state, err
			}
			if abandoned {
				if err := removeAbandoned(ctx, backend, stream.Directory(), name.base, options.Failpoint); err != nil {
					return r, state, err
				}
				r.repaired = place{first: name.first}
				break
			}
		}
		if name.first != r.Next {
			return r, state, corrupt("segment gap/overlap at %s", name.base)
		}
		if name.open && i != len(names)-1 {
			return r, state, corrupt("interior open segment")
		}
		summary, scanned, incomplete, err := scanFile(ctx, backend, stream, name, previous, visit)
		if err != nil {
			return r, state, err
		}
		state = scanned
		if _, exists := identities[summary.Open.Segment]; exists {
			return r, state, corrupt("reused segment identity")
		}
		identities[summary.Open.Segment] = struct{}{}
		if incomplete != nil {
			if !name.open || i != len(names)-1 {
				return r, state, corrupt("closed/interior incomplete frame")
			}
			tail = incomplete
		}
		if summary.Last == math.MaxUint64 {
			return r, state, fmt.Errorf("sequence exhausted: %w", ErrLimit)
		}
		r.Next = summary.Last + 1
		previous = summary.Seal
		r.Segments = append(r.Segments, summary)
	}
	if tail != nil {
		if options.Repair == nil {
			return r, state, &TornTail{*tail}
		}
		if err := options.Repair(ctx, *tail); err != nil {
			return r, state, fmt.Errorf("tail authority/evidence: %w", err)
		}
		if err := truncateTail(ctx, backend, *tail, options.Failpoint); err != nil {
			return r, state, err
		}
		last := &r.Segments[len(r.Segments)-1]
		last.Size = tail.Boundary
		r.repaired = place{first: last.Open.First, offset: tail.Boundary}
	}
	for i := range r.Segments {
		s := &r.Segments[i]
		if s.Seal != nil && strings.HasSuffix(s.Name, "-open.hfj") {
			closed := stream.Directory() + "/" + closedName(s.Open.First, s.Last)
			if err := syncExisting(ctx, backend, s.Name, options.Failpoint); err != nil {
				return r, state, err
			}
			if err := publish(ctx, backend, s.Name, closed, options.Failpoint); err != nil {
				return r, state, err
			}
			s.Name = closed
			r.repaired = place{first: s.Open.First, offset: s.Size}
		}
	}
	return r, state, nil
}

func discover(ctx context.Context, backend Backend, dir string, limits Limits) ([]segmentName, error) {
	limits = defaultLimits(limits)
	if limits.Segments < 1 || limits.Bytes < 1 {
		return nil, fmt.Errorf("invalid recovery limits")
	}
	d, err := backend.OpenDir(ctx, dir)
	if err != nil {
		return nil, fmt.Errorf("discover journal: %w", err)
	}
	defer func() { _ = d.Close() }()
	var names []segmentName
	var total int64
	for {
		entries, err := d.ReadDir(ctx, 64)
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("discover journal: %w", err)
		}
		for _, entry := range entries {
			if len(names) >= limits.Segments {
				return nil, ErrLimit
			}
			if !entry.Info.Mode.IsRegular() || entry.Info.Links != 1 || entry.Info.Size < 0 || entry.Info.Size > 268435456 || entry.Info.Size > limits.Bytes-total {
				return nil, fmt.Errorf("journal entry %s: %w", entry.Name, ErrLimit)
			}
			n, parseErr := parseName(entry.Name)
			if parseErr != nil {
				return nil, parseErr
			}
			n.size = entry.Info.Size
			total += n.size
			names = append(names, n)
		}
		if errors.Is(err, io.EOF) {
			break
		}
	}
	sort.Slice(names, func(i, j int) bool { return names[i].first < names[j].first })
	return names, nil
}

func scanFile(ctx context.Context, backend Backend, stream Stream, name segmentName, previous *record.FrameRef, visit func(Entry)) (Summary, scanState, *Tail, error) {
	full := stream.Directory() + "/" + name.base
	summary := Summary{Name: full, Size: name.size}
	state := scanState{digest: sha256.New()}
	f, err := backend.Open(ctx, full, os.O_RDONLY, 0)
	if err != nil {
		return summary, state, nil, err
	}
	defer func() { _ = f.Close() }()
	window := newScanWindow(f, name.size)
	for state.offset < name.size {
		data, r, err := readFrame(ctx, window, state.offset, name.size)
		if err != nil {
			var frameErr *record.Error
			if errors.As(err, &frameErr) && frameErr.Kind == record.Torn && state.count > 0 && name.open {
				if err := validateTail(stream, summary, state, data); err != nil {
					return summary, state, nil, err
				}
				return summary, state, &Tail{Name: full, Boundary: state.offset, Size: name.size}, nil
			}
			if errors.As(err, &frameErr) && frameErr.Kind == record.Torn {
				return summary, state, nil, corrupt("closed/interior truncation or interrupted OPEN in %s", full)
			}
			return summary, state, nil, fmt.Errorf("%s at %d: %w", full, state.offset, err)
		}
		ref, err := consume(stream, &summary, &state, r, data, previous)
		if err != nil {
			return summary, state, nil, err
		}
		workstats.RecordRead(len(data))
		if summary.Open.First != name.first {
			return summary, state, nil, corrupt("OPEN differs from filename")
		}
		if summary.Seal != nil && state.offset != name.size {
			return summary, state, nil, corrupt("bytes after SEAL")
		}
		if visit != nil {
			visit(Entry{Bytes: data, Record: r, Reference: *cloneReference(&ref)})
		}
	}
	if state.count == 0 {
		return summary, state, nil, corrupt("missing/incomplete OPEN")
	}
	if summary.Open.First != name.first {
		return summary, state, nil, corrupt("OPEN differs from filename")
	}
	if !name.open && (summary.Seal == nil || name.last != summary.Last) {
		return summary, state, nil, corrupt("closed filename/seal mismatch")
	}
	return summary, state, nil, nil
}

// consume checks the next frame of a segment and returns its reference. r must be
// what record.Decode returned for this data, which readFrame has just read: neither
// is decoded, encoded or hashed again by who takes the reference (task 6m5).
func consume(stream Stream, summary *Summary, state *scanState, r record.Record, data []byte, previous *record.FrameRef) (ref record.FrameRef, err error) {
	if summary.Seal != nil {
		return ref, corrupt("bytes after SEAL")
	}
	if !stream.matches(r.Header) {
		return ref, corrupt("frame history differs from stream")
	}
	if state.count == 0 {
		open, ok := r.Payload.(record.SegmentOpen)
		if !ok || open.First != r.Header.Sequence || !sameReference(open.PreviousSeal, previous) {
			return ref, corrupt("OPEN/predecessor mismatch")
		}
		ref, err = record.DecodedReference(r, data)
		if err != nil {
			return ref, err
		}
		if !stream.referenceMatches(ref) {
			return ref, corrupt("OPEN stream role")
		}
		// The reader returns the decoded frame to its caller. Keep independent
		// pointer fields for later SEAL validation and predecessor checks.
		summary.Open = cloneOpen(open)
	} else {
		if state.last == math.MaxUint64 || r.Header.Sequence != state.last+1 {
			return ref, corrupt("noncontiguous sequence")
		}
		switch p := r.Payload.(type) {
		case record.SegmentOpen:
			return ref, corrupt("interior OPEN")
		case record.SegmentSeal:
			var digest record.Hash
			copy(digest[:], state.digest.Sum(nil))
			if p.Segment != summary.Open.Segment || p.First != summary.Open.First || p.LastBeforeSeal != state.last || p.FrameCount != state.count || p.ByteCount != uint64(state.offset) || p.ContentSHA256 != digest {
				return ref, corrupt("SEAL hash/count/identity")
			}
			ref, err = record.DecodedSealReference(r, data, summary.Open)
			if err != nil {
				return ref, err
			}
			if !stream.referenceMatches(ref) {
				return ref, corrupt("SEAL stream role")
			}
			summary.Seal = cloneReference(&ref)
		default:
			ref, err = record.DecodedReference(r, data)
			if err != nil {
				return ref, err
			}
			if !stream.referenceMatches(ref) {
				return ref, corrupt("record stream role")
			}
		}
	}
	if uint64(state.offset)+uint64(len(data)) > summary.Open.MaximumBytes {
		return ref, corrupt("segment exceeds OPEN maximum")
	}
	if summary.Seal == nil && uint64(state.offset)+uint64(len(data))+sealBytes > summary.Open.MaximumBytes {
		return ref, corrupt("missing reserved SEAL space")
	}
	if summary.Seal == nil {
		_, _ = state.digest.Write(data)
		workstats.Hashed(len(data))
		state.count++
	}
	state.last = r.Header.Sequence
	state.offset += int64(len(data))
	summary.Last = state.last
	return ref, nil
}

// abandonedOpen reports whether the newest segment file, which follows a
// verified SEAL, is an interrupted rotation (task b65): empty, or holding only
// a torn first frame whose visible header is the OPEN this stream expects at
// next. Such a file holds no record: every acknowledged frame is in the sealed
// segments before it (the writer syncs the SEAL before it creates the file).
// A complete first frame is not abandoned; scanFile then verifies it as
// usual, so any record in the file keeps failing closed.
func abandonedOpen(ctx context.Context, backend Backend, stream Stream, name segmentName, next uint64) (bool, error) {
	if name.size == 0 {
		return true, nil
	}
	full := stream.Directory() + "/" + name.base
	f, err := backend.Open(ctx, full, os.O_RDONLY, 0)
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()
	data, _, err := readFrame(ctx, newScanWindow(f, name.size), 0, name.size)
	var frameErr *record.Error
	if err == nil || !errors.As(err, &frameErr) || frameErr.Kind != record.Torn {
		return false, nil
	}
	if len(data) < 144 {
		return true, nil
	}
	var h record.Header
	copy(h.Volume[:], data[32:48])
	copy(h.Generation[:], data[48:64])
	copy(h.Configuration[:], data[64:80])
	h.Epoch = binary.BigEndian.Uint64(data[80:88])
	h.Sequence = binary.BigEndian.Uint64(data[88:96])
	copy(h.Incarnation[:], data[112:128])
	if kind := binary.BigEndian.Uint16(data[14:16]); kind != 67 || !stream.matches(h) || h.Sequence != next || stream.Kind == 2 && h.Incarnation != stream.ReporterIncarnation {
		return false, corrupt("incomplete first frame of %s is not this stream's next OPEN", full)
	}
	return true, nil
}

// removeAbandoned completes an interrupted rotation as the writer would have
// left it before creating the file: it removes the record-free newest segment
// file and syncs the directory, so the stream ends in its verified SEAL.
func removeAbandoned(ctx context.Context, backend Backend, dir, base string, fail func(string) error) error {
	if err := hit(fail, "before-remove"); err != nil {
		return err
	}
	if err := backend.Unlink(ctx, dir+"/"+base); err != nil {
		return err
	}
	if err := hit(fail, "after-remove"); err != nil {
		return err
	}
	return syncDirectory(ctx, backend, dir, fail)
}

func defaultLimits(limits Limits) Limits {
	if limits.Segments == 0 {
		limits.Segments = 1024
	}
	if limits.Bytes == 0 {
		limits.Bytes = 1 << 30
	}
	return limits
}

func readFrame(ctx context.Context, f frameReader, offset, size int64) ([]byte, record.Record, error) {
	var r record.Record
	remaining := size - offset
	header := make([]byte, min(remaining, 144))
	if _, err := f.ReadAt(ctx, header, offset); err != nil {
		return nil, r, err
	}
	_, err := record.Decode(header)
	var frameErr *record.Error
	if !errors.As(err, &frameErr) || frameErr.Kind != record.Torn {
		return nil, r, err
	}
	if len(header) < 144 {
		return header, r, err
	}
	total := int64(binary.BigEndian.Uint32(header[20:]))
	// Decode already validated prefix, header identities and bounded lengths.
	if total > remaining {
		return header, r, err
	}
	data := make([]byte, total)
	copy(data, header)
	if _, err := f.ReadAt(ctx, data[144:], offset+144); err != nil {
		return nil, r, err
	}
	r, err = record.Decode(data)
	// Torn is meaningful only when the outer physical frame is incomplete.
	// Nested evidence/parser failures in complete bytes are never repairable.
	if errors.As(err, &frameErr) && frameErr.Kind == record.Torn {
		return data, r, corrupt("complete outer frame rejected: %v", err)
	}
	return data, r, err
}

func validateTail(stream Stream, summary Summary, state scanState, header []byte) error {
	if len(header) < 144 {
		return nil
	}
	var h record.Header
	copy(h.Volume[:], header[32:48])
	copy(h.Generation[:], header[48:64])
	copy(h.Configuration[:], header[64:80])
	h.Epoch = binary.BigEndian.Uint64(header[80:88])
	h.Sequence = binary.BigEndian.Uint64(header[88:96])
	copy(h.Incarnation[:], header[112:128])
	if !stream.matches(h) || state.last == math.MaxUint64 || h.Sequence != state.last+1 || stream.Kind == 2 && h.Incarnation != stream.ReporterIncarnation {
		return corrupt("incomplete frame has conflicting stream identity/sequence")
	}
	kind := binary.BigEndian.Uint16(header[14:16])
	if kind == 67 || stream.Kind == 1 && kind >= 48 && kind <= 50 || stream.Kind == 2 && kind != 68 && (kind < 48 || kind > 50) {
		return corrupt("incomplete frame has wrong stream role")
	}
	total := uint64(binary.BigEndian.Uint32(header[20:24]))
	reserve := uint64(sealBytes)
	if kind == 68 {
		reserve = 0
		if total != sealBytes {
			return corrupt("incomplete SEAL length")
		}
	}
	if uint64(state.offset)+total+reserve > summary.Open.MaximumBytes {
		return corrupt("incomplete frame exceeds segment capacity")
	}
	return nil
}

func truncateTail(ctx context.Context, backend Backend, tail Tail, fail func(string) error) error {
	f, err := backend.Open(ctx, tail.Name, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if err := hit(fail, "before-truncate"); err != nil {
		return err
	}
	if err := f.Truncate(ctx, tail.Boundary); err != nil {
		return err
	}
	if err := hit(fail, "after-truncate"); err != nil {
		return err
	}
	return syncFile(ctx, f, fail)
}

func syncExisting(ctx context.Context, backend Backend, name string, fail func(string) error) error {
	f, err := backend.Open(ctx, name, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	return syncFile(ctx, f, fail)
}

func parseName(base string) (segmentName, error) {
	n := segmentName{base: base}
	if len(base) < 29 || base[20] != '-' || !strings.HasSuffix(base, ".hfj") {
		return n, corrupt("invalid segment filename %s", base)
	}
	first, err := strconv.ParseUint(base[:20], 10, 64)
	if err != nil || first == 0 || fmt.Sprintf("%020d", first) != base[:20] {
		return n, corrupt("invalid first sequence")
	}
	n.first = first
	if base[21:] == "open.hfj" {
		n.open = true
		return n, nil
	}
	if len(base) != 45 {
		return n, corrupt("invalid closed filename")
	}
	last, err := strconv.ParseUint(base[21:41], 10, 64)
	if err != nil || last <= first || fmt.Sprintf("%020d", last) != base[21:41] {
		return n, corrupt("invalid final sequence")
	}
	n.last = last
	return n, nil
}

func closedName(first, last uint64) string { return fmt.Sprintf("%020d-%020d.hfj", first, last) }

func publish(ctx context.Context, backend Backend, oldname, newname string, fail func(string) error) error {
	if _, err := backend.Stat(ctx, newname); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return err
		}
		return corrupt("publication destination already exists")
	}
	if err := hit(fail, "before-rename"); err != nil {
		return err
	}
	if err := backend.Rename(ctx, oldname, newname); err != nil {
		return err
	}
	if err := hit(fail, "after-rename"); err != nil {
		return err
	}
	return syncDirectory(ctx, backend, newname[:strings.LastIndexByte(newname, '/')], fail)
}

func syncFile(ctx context.Context, file vfs.File, fail func(string) error) error {
	if err := hit(fail, "before-sync"); err != nil {
		return err
	}
	if err := file.Sync(ctx); err != nil {
		return err
	}
	return hit(fail, "after-sync")
}

func syncDirectory(ctx context.Context, backend Backend, dir string, fail func(string) error) error {
	if err := hit(fail, "before-directory-sync"); err != nil {
		return err
	}
	if err := backend.SyncDir(ctx, dir); err != nil {
		return err
	}
	return hit(fail, "after-directory-sync")
}
