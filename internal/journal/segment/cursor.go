package segment

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"math"
	"os"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
	"git.buetow.org/homelabfs/internal/workstats"
)

// Cursor is a reusable verified view of one stream for a long-lived reader
// (task te4). The first Refresh runs the complete verification and decodes every
// frame; later calls decode only frames appended since.
//
// Integrity is not weakened by remembering the verified prefix: every Refresh
// first proves that the already verified bytes are unchanged, by rediscovering
// the directory (same segment names and sizes, only the last segment may grow
// or be renamed by its SEAL publication, and only while it is unsealed) and rehashing the raw bytes of every
// verified segment against the SHA-256 recorded when they were decoded. Equal
// bytes under the same stream and predecessor make every structural check
// (sequence, OPEN/SEAL, digest, stream role, capacity) give the same result,
// so only appended bytes need decoding, and they pass through the exact
// consume() checks Recover and Reader use. Any difference at all (rewrite,
// truncation, reordering, renaming, a torn tail, a decode failure) discards
// the cursor and reruns the complete verification, so the caller observes
// exactly what a fresh OpenReader would. The prefix check is one sequential
// SHA-256 pass without decoding, allocation per frame or reference building.
//
// Callers must exclude stream mutation for the duration of each Refresh, as
// for Recover and Reader. A Cursor is not safe for concurrent use.
type Cursor struct {
	fs       Backend
	stream   Stream
	options  RecoveryOptions
	verified []verifiedSegment
	state    scanState
	summary  Summary
	previous *record.FrameRef
	next     uint64
	ids      map[record.UUID]struct{}
	valid    bool
	// identity is the file identity of the last scanned segment, which
	// Extend requires unchanged (task f55).
	identity vfs.Identity
	// unfinished is where the last scan ended because something was unfinished
	// there that Recover may complete or cut off; the zero place for all else.
	unfinished place
}

// verifiedSegment pins the exact raw bytes [0,size) decoded so far, plus the
// filename they were read under.
type verifiedSegment struct {
	name segmentName
	size int64
	raw  [32]byte
	// sealed: the segment ends in its SEAL and may never change again.
	sealed bool
	// id is the segment identity of its OPEN.
	id record.UUID
}

// NewCursor binds a cursor to a stream; nothing is read until Refresh.
func NewCursor(backend Backend, stream Stream, options RecoveryOptions) *Cursor {
	return &Cursor{fs: backend, stream: stream, options: options}
}

// Refresh verifies the stream and calls visit for every frame not yet
// visited, in stream order. reset is called first whenever the cursor had to
// start over (first use or any change to verified bytes); the caller must
// then forget every frame it was previously given. On error the cursor is
// discarded, so the next call reverifies everything, and the caller must
// likewise discard every frame already passed to visit (reset can come twice in
// one call, when a rebuild finds a stream to repair): a failed rebuild may
// have called reset and then visited some frames, or failed before reset, so
// what the caller holds is not a verified stream (fsservice.journalIndex
// clears its frames on any Refresh error).
func (c *Cursor) Refresh(ctx context.Context, reset func(), visit func(Entry) error) error {
	if c.valid {
		names, err := discoverRetained(ctx, c.fs, c.stream.Directory(), c.options)
		if err == nil && c.prefixIntact(ctx, names) {
			if err = c.scan(ctx, names, visit); err == nil {
				return nil
			}
		}
	}
	return c.rebuild(ctx, reset, visit)
}

// rebuild is the complete verification. A stream that needs neither repair nor a
// publication is verified, visited and pinned in one reading (task 6m5): scan
// applies to every frame and segment the checks that Recover applies. When it
// finds something wrong, Recover decides, with its repair and SEAL publication
// side effects, exactly as OpenReader.
//
// What the first reading found is forgotten only if Recover repaired just that,
// in that place; then a second reading visits every frame from the first retained
// segment. Else it is the result, also when Recover finds nothing: an I/O error, a
// wrong checksum or a refusal by visit that comes once is no less an error. Names
// and sizes would not tell: a repair can leave them as they were, and one at the
// end says nothing about damage before it.
func (c *Cursor) rebuild(ctx context.Context, reset func(), visit func(Entry) error) error {
	c.valid = false
	_, found := firstSequence(c.stream, c.options.PreviousSeal)
	if found == nil {
		if found = c.scanAll(ctx, reset, visit); found == nil {
			return nil
		}
	}
	r, err := Recover(ctx, c.fs, c.stream, c.options)
	if err != nil {
		return err
	}
	if r.repaired == (place{}) || r.repaired != c.unfinished {
		return found
	}
	return c.scanAll(ctx, reset, visit)
}

// scanAll scans from the first retained segment.
func (c *Cursor) scanAll(ctx context.Context, reset func(), visit func(Entry) error) error {
	c.unfinished = place{}
	names, err := discoverRetained(ctx, c.fs, c.stream.Directory(), c.options)
	if err != nil {
		return err
	}
	c.verified, c.ids = nil, map[record.UUID]struct{}{}
	c.previous, c.next = cloneReference(c.options.PreviousSeal), 1
	if c.previous != nil {
		c.next = c.previous.Position.Sequence + 1
	}
	reset()
	return c.scan(ctx, names, visit)
}

// prefixIntact proves the verified bytes are still exactly on disk. Only the
// last verified segment, and only while it is still unsealed, may have grown
// or been renamed from its open name to the closed name its SEAL publishes.
// Every other verified segment, a sealed last one included, must keep its
// exact name and size: bytes appended after a verified SEAL would otherwise
// never be decoded (scan resumes after a sealed segment), whereas Recover
// refuses them ("bytes after SEAL"), so they force the complete rebuild.
func (c *Cursor) prefixIntact(ctx context.Context, names []segmentName) bool {
	if len(names) < len(c.verified) {
		return false
	}
	last := len(c.verified) - 1
	for i, v := range c.verified {
		n := names[i]
		growable := i == last && c.summary.Seal == nil
		renamed := growable && v.name.open && !n.open && n.first == v.name.first
		if n.base != v.name.base && !renamed || n.size < v.size || !growable && n.size != v.size {
			return false
		}
		if !c.rawMatches(ctx, n.base, v) {
			return false
		}
	}
	return true
}

// rawMatches rehashes the verified byte range of one segment file.
func (c *Cursor) rawMatches(ctx context.Context, base string, v verifiedSegment) bool {
	f, err := c.fs.Open(ctx, c.stream.Directory()+"/"+base, os.O_RDONLY, 0)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	digest := sha256.New()
	buffer := make([]byte, scanWindowBytes)
	for offset := int64(0); offset < v.size; {
		chunk := buffer[:min(int64(len(buffer)), v.size-offset)]
		n, err := f.ReadAt(ctx, chunk, offset)
		if err != nil && (!errors.Is(err, io.EOF) || n != len(chunk)) || n != len(chunk) {
			return false
		}
		_, _ = digest.Write(chunk)
		offset += int64(n)
	}
	return bytes.Equal(digest.Sum(nil), v.raw[:])
}

// scan decodes every byte after the verified prefix: first the tail of the
// last verified segment (unless sealed), then each new segment.
func (c *Cursor) scan(ctx context.Context, names []segmentName, visit func(Entry) error) error {
	return c.scanFrom(ctx, names, 0, visit)
}

// scanFrom is scan over a window of the directory: names[j] is the stream's
// segment number base+j, and the window must reach back to the segment scan
// resumes in (task f55 passes only the tail, without listing the directory).
func (c *Cursor) scanFrom(ctx context.Context, names []segmentName, base int, visit func(Entry) error) error {
	c.valid = false
	start := len(c.verified)
	if start > 0 && c.summary.Seal == nil {
		start--
	}
	if start < base {
		return corrupt("tail window does not reach the verified tail")
	}
	for i := start; i < base+len(names); i++ {
		if err := c.scanSegment(ctx, names[i-base], i, i == base+len(names)-1, visit); err != nil {
			return err
		}
	}
	c.valid = true
	return nil
}

// scanSegment decodes names[i] from the cursor's position in it: resuming
// the last verified (unsealed) segment, or starting a new one with the gap,
// interior-OPEN and identity checks Recover applies.
func (c *Cursor) scanSegment(ctx context.Context, n segmentName, i int, last bool, visit func(Entry) error) error {
	if n.open && !last {
		return corrupt("interior open segment")
	}
	if i == len(c.verified) {
		if n.first != c.next {
			return corrupt("segment gap/overlap at %s", n.base)
		}
		c.summary, c.state = Summary{}, scanState{digest: sha256.New()}
		c.verified = append(c.verified, verifiedSegment{})
	}
	c.summary.Name, c.summary.Size = c.stream.Directory()+"/"+n.base, n.size
	f, err := c.fs.Open(ctx, c.summary.Name, os.O_RDONLY, 0)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	info, err := c.fs.Stat(ctx, c.summary.Name)
	if err != nil {
		return err
	}
	c.identity = info.Identity
	window := newScanWindow(f, n.size)
	for c.state.offset < n.size {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := c.scanFrame(ctx, window, n, visit); err != nil {
			return err
		}
	}
	return c.finishSegment(n, i)
}

// scanFrame reads, verifies and visits one frame, mirroring Reader.next.
// A torn or corrupt frame is an error here: only the complete verification
// (rebuild) decides between repair and refusal.
func (c *Cursor) scanFrame(ctx context.Context, window *scanWindow, n segmentName, visit func(Entry) error) error {
	data, frame, err := readFrame(ctx, window, c.state.offset, n.size)
	if err != nil {
		var frameErr *record.Error
		if errors.As(err, &frameErr) && frameErr.Kind == record.Torn {
			c.unfinished = place{first: n.first, offset: c.state.offset}
		}
		return err
	}
	first := c.state.count == 0
	ref, err := consume(c.stream, &c.summary, &c.state, frame, data, c.previous)
	if err != nil {
		return err
	}
	workstats.RecordRead(len(data))
	if first {
		if c.summary.Open.First != n.first {
			return corrupt("OPEN differs from filename")
		}
		if _, exists := c.ids[c.summary.Open.Segment]; exists {
			return corrupt("reused segment identity")
		}
		c.ids[c.summary.Open.Segment] = struct{}{}
	}
	if c.summary.Seal != nil && c.state.offset != n.size {
		return corrupt("bytes after SEAL")
	}
	if c.summary.Seal != nil {
		// consume hashed all before the SEAL for its content digest and needs that no
		// more: with the SEAL it is the hash of the whole file, which finishSegment pins.
		_, _ = c.state.digest.Write(data)
	}
	return visit(Entry{Bytes: data, Record: frame, Reference: *cloneReference(&ref)})
}

// finishSegment applies Recover's whole-file checks and pins the segment's
// verified bytes. A SEAL still under its open name is an unfinished
// publication that only the complete verification may complete.
func (c *Cursor) finishSegment(n segmentName, i int) error {
	if c.state.count == 0 {
		c.unfinished = place{first: n.first}
		return corrupt("missing/incomplete OPEN")
	}
	if !n.open && (c.summary.Seal == nil || n.last != c.summary.Last) {
		return corrupt("closed filename/seal mismatch")
	}
	if n.open && c.summary.Seal != nil {
		c.unfinished = place{first: n.first, offset: c.state.offset}
		return corrupt("unpublished SEAL")
	}
	if c.summary.Last == math.MaxUint64 {
		return fmt.Errorf("sequence exhausted: %w", ErrLimit)
	}
	c.verified[i] = verifiedSegment{name: n, size: n.size, raw: [32]byte(c.state.digest.Sum(nil)), sealed: c.summary.Seal != nil, id: c.summary.Open.Segment}
	c.next = c.summary.Last + 1
	if c.summary.Seal != nil {
		c.previous = cloneReference(c.summary.Seal)
	}
	return nil
}
