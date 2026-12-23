package segment

import (
	"context"
	"fmt"
	"os"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Journal trim (storage step S6, T2; docs/design/Storage-core-S5-plan.md
// 4 item 2, 6.1 and 7). TrimClosed is the only code that unlinks a segment
// of a live stream behind a checkpoint floor; recovery's removal of an
// abandoned rotation file (b65) is the other unlink in this package.

// Removed is one segment TrimClosed unlinked.
type Removed struct {
	Name     string
	Segment  record.UUID
	First    uint64
	Last     uint64
	Size     int64
	Previous *record.FrameRef
}

// TrimClosed unlinks, oldest first, the closed segments of stream whose
// last frame is at or below floor, a SEAL. Each unlink is followed by a
// directory sync. It unlinks nothing, and returns an error, unless the
// segment that ends at floor is followed by a segment whose OPEN names
// floor as its previous SEAL (6.1 item 6: the journal never ends in an
// unlinked SEAL, and the floor is the SEAL on disk). A floor whose segments
// are already gone (a repeated trim) is a no-op. fail is the crash seam,
// hit as "trim-before-unlink", "trim-unlinked" and "trim-dir-synced" per
// segment. The caller excludes every reader and writer of the stream.
func TrimClosed(ctx context.Context, backend Backend, stream Stream, limits Limits, floor record.FrameRef, fail func(string) error) ([]Removed, error) {
	if !stream.valid() || !stream.referenceMatches(floor) || floor.Position.Sequence == 0 {
		return nil, fmt.Errorf("invalid trim floor")
	}
	at := floor.Position.Sequence
	names, err := discover(ctx, backend, stream.Directory(), limits)
	if err != nil {
		return nil, err
	}
	var victims []segmentName
	successor := -1
	for i, n := range names {
		switch {
		case n.first == at+1:
			successor = i
		case n.first > at:
		case n.open || n.last > at:
			return nil, corrupt("trim floor %d is inside segment %s", at, n.base)
		default:
			victims = append(victims, n)
		}
	}
	if len(victims) == 0 {
		return nil, nil
	}
	if victims[len(victims)-1].last != at {
		return nil, corrupt("no closed segment ends at the trim floor %d", at)
	}
	if successor < 0 {
		return nil, corrupt("trim floor %d has no successor segment", at)
	}
	open, err := readOpen(ctx, backend, stream, names[successor])
	if err != nil {
		return nil, err
	}
	if !sameReference(open.PreviousSeal, &floor) {
		return nil, corrupt("the OPEN after trim floor %d does not name it", at)
	}
	var removed []Removed
	for _, n := range victims {
		o, err := readOpen(ctx, backend, stream, n)
		if err != nil {
			return removed, err
		}
		full := stream.Directory() + "/" + n.base
		if err := hit(fail, "trim-before-unlink"); err != nil {
			return removed, err
		}
		if err := backend.Unlink(ctx, full); err != nil {
			return removed, err
		}
		removed = append(removed, Removed{Name: full, Segment: o.Segment, First: n.first, Last: n.last, Size: n.size, Previous: cloneReference(o.PreviousSeal)})
		if err := hit(fail, "trim-unlinked"); err != nil {
			return removed, err
		}
		if err := backend.SyncDir(ctx, stream.Directory()); err != nil {
			return removed, err
		}
		if err := hit(fail, "trim-dir-synced"); err != nil {
			return removed, err
		}
	}
	return removed, nil
}

// readOpen reads and verifies the first frame of a segment file: this
// stream's OPEN for the file's first sequence.
func readOpen(ctx context.Context, backend Backend, stream Stream, n segmentName) (record.SegmentOpen, error) {
	full := stream.Directory() + "/" + n.base
	f, err := backend.Open(ctx, full, os.O_RDONLY, 0)
	if err != nil {
		return record.SegmentOpen{}, err
	}
	defer func() { _ = f.Close() }()
	_, r, err := readFrame(ctx, newScanWindow(f, n.size), 0, n.size)
	if err != nil {
		return record.SegmentOpen{}, fmt.Errorf("%s: %w", full, err)
	}
	open, ok := r.Payload.(record.SegmentOpen)
	if !ok || !stream.matches(r.Header) || open.First != n.first || r.Header.Sequence != n.first {
		return record.SegmentOpen{}, corrupt("%s does not start with this stream's OPEN", full)
	}
	return cloneOpen(open), nil
}

// FirstRetained is the first sequence of the oldest segment file of the
// stream (0 when it has none): a trimmed journal starts after its floor.
func FirstRetained(ctx context.Context, backend Backend, stream Stream, limits Limits) (uint64, error) {
	names, err := discover(ctx, backend, stream.Directory(), limits)
	if err != nil || len(names) == 0 {
		return 0, err
	}
	return names[0].first, nil
}

// retained drops T2's leftovers from names when options anchor a trimmed
// journal (Trimmed): closed segments ending at or below the anchor, which
// an interrupted trim did not unlink yet. They still count against the
// discovery limits. A segment that straddles the anchor is corrupt.
func retained(names []segmentName, options RecoveryOptions) (kept, leftovers []segmentName, err error) {
	if !options.Trimmed || options.PreviousSeal == nil {
		return names, nil, nil
	}
	at := options.PreviousSeal.Position.Sequence
	for len(names) > 0 && names[0].first <= at {
		if names[0].open || names[0].last > at {
			return nil, nil, corrupt("segment %s straddles the journal anchor %d", names[0].base, at)
		}
		leftovers = append(leftovers, names[0])
		names = names[1:]
	}
	return names, leftovers, nil
}

// discoverRetained is discover followed by retained.
func discoverRetained(ctx context.Context, backend Backend, dir string, options RecoveryOptions) ([]segmentName, error) {
	names, err := discover(ctx, backend, dir, options.Limits)
	if err != nil {
		return nil, err
	}
	names, _, err = retained(names, options)
	return names, err
}

// SyncAfter is J0 of storage step S6b (task m65,
// docs/design/Storage-core-S6b-plan.md section 2, Q17): it syncs every
// segment file that may hold a frame after sequence after (the open
// segment and every closed one ending above it), then the stream
// directory, so every frame a redo reads after a kept mark is durable
// before anything depends on it. It returns the number of files synced.
func SyncAfter(ctx context.Context, backend Backend, stream Stream, limits Limits, after uint64) (int, error) {
	names, err := discover(ctx, backend, stream.Directory(), limits)
	if err != nil {
		return 0, err
	}
	synced := 0
	for _, n := range names {
		if !n.open && n.last <= after {
			continue
		}
		if err = syncExisting(ctx, backend, stream.Directory()+"/"+n.base, nil); err != nil {
			return synced, fmt.Errorf("J0 sync %s: %w", n.base, err)
		}
		synced++
	}
	if err = syncDirectory(ctx, backend, stream.Directory(), nil); err != nil {
		return synced, fmt.Errorf("J0 directory sync: %w", err)
	}
	return synced, nil
}
