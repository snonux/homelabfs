package segment

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// ErrTailChanged reports that the stream no longer continues the cursor's
// verified tail the way the cursor expects. The caller must run the complete
// verification (Refresh after Invalidate, or a fresh Reader).
var ErrTailChanged = errors.New("journal tail differs from the verified tail")

// ErrPrefixChanged reports that verified journal bytes changed on disk.
var ErrPrefixChanged = errors.New("verified journal prefix changed")

// Invalidate forgets the verified state, so the next Refresh runs the
// complete verification and the next Extend refuses.
func (c *Cursor) Invalidate() { c.valid = false }

// Valid reports whether Extend may continue from the verified tail.
func (c *Cursor) Valid() bool { return c.valid && len(c.verified) > 0 }

// Extend decodes only the frames appended after the verified tail (task f55),
// through the same per-frame and per-segment checks as Refresh (consume, the
// OPEN, gap, identity, SEAL and filename checks). Unlike Refresh it does not
// rehash the verified prefix: that is the job of the complete verification
// and of the background check (CheckVerified). It does require the tail
// itself to be as left: the last verified segment keeps its file identity
// (also across the rename its SEAL publishes) and does not shrink, and only
// the writer's own rotation (SEAL publication and a successor OPEN) may
// follow it. Normally it stats one file; only after
// a rotation does it list the directory, comparing the names and sizes of
// the verified segments. Any difference or error invalidates the cursor and
// returns an error; the caller then runs the complete verification.
// Callers exclude appends for the duration, as for Refresh.
func (c *Cursor) Extend(ctx context.Context, visit func(Entry) error) error {
	if !c.Valid() {
		c.valid = false
		return ErrTailChanged
	}
	err := c.extend(ctx, visit)
	if err != nil {
		c.valid = false
	}
	return err
}

func (c *Cursor) extend(ctx context.Context, visit func(Entry) error) error {
	last := len(c.verified) - 1
	v := c.verified[last]
	dir := c.stream.Directory()
	candidate, base := v.name, last
	if v.sealed {
		candidate, base = segmentName{base: fmt.Sprintf("%020d-open.hfj", c.next), first: c.next, open: true}, last+1
	}
	info, err := c.fs.Stat(ctx, dir+"/"+candidate.base)
	switch {
	case err == nil:
		if !info.Mode.IsRegular() || info.Links != 1 {
			return ErrTailChanged
		}
		if base == last && (info.Identity != c.identity || info.Size < v.size) {
			return ErrTailChanged
		}
		candidate.size = info.Size
		return c.scanFrom(ctx, []segmentName{candidate}, base, visit)
	case !errors.Is(err, fs.ErrNotExist):
		return err
	}
	// The tail was rotated: its open name became the closed name its SEAL
	// publishes. List the directory once and compare only names and sizes of
	// the verified segments; their bytes are the background check's job.
	names, err := discoverRetained(ctx, c.fs, dir, c.options)
	if err != nil {
		return err
	}
	if !c.prefixShape(names) {
		return ErrTailChanged
	}
	// A SEAL publication renames the tail; a rename keeps the file, so its
	// identity must still be the verified one.
	if info, err := c.fs.Stat(ctx, dir+"/"+names[last].base); err != nil || info.Identity != c.identity {
		return ErrTailChanged
	}
	return c.scanFrom(ctx, names[last:], last, visit)
}

// prefixShape is prefixIntact without the rehash: the same name and size
// rules, applied to metadata only.
func (c *Cursor) prefixShape(names []segmentName) bool {
	if len(names) < len(c.verified) {
		return false
	}
	last := len(c.verified) - 1
	for i, v := range c.verified {
		n := names[i]
		growable := i == last && !v.sealed
		renamed := growable && v.name.open && !n.open && n.first == v.name.first
		if n.base != v.name.base && !renamed || n.size < v.size || !growable && n.size != v.size {
			return false
		}
	}
	return true
}

// VerifiedSegment is one segment's verified byte range as the cursor pinned
// it: the first sequence, which no other segment has and which stays when a
// SEAL renames the file, the file name, the verified length and the SHA-256
// of those bytes.
type VerifiedSegment struct {
	First  uint64
	Name   string
	Size   int64
	SHA256 [32]byte
	Sealed bool
}

// Verified returns the cursor's pin of verified segment i, for the
// background check. DropThrough moves the segments to lower numbers, so a
// number names the same segment only under one hold of the caller's lock,
// which this needs like every Cursor method. VerifiedFrom has no such limit.
func (c *Cursor) Verified(i int) (VerifiedSegment, bool) {
	if !c.valid || i < 0 || i >= len(c.verified) {
		return VerifiedSegment{}, false
	}
	v := c.verified[i]
	return VerifiedSegment{First: v.name.first, Name: c.stream.Directory() + "/" + v.name.base, Size: v.size, SHA256: v.raw, Sealed: v.sealed}, true
}

// VerifiedFrom returns the cursor's pin of the verified segment whose first
// sequence is first; false when a trim dropped it (DropThrough) or the cursor
// is not valid. Like every Cursor method it needs the caller's lock.
func (c *Cursor) VerifiedFrom(first uint64) (VerifiedSegment, bool) {
	i, ok := slices.BinarySearchFunc(c.verified, first, func(v verifiedSegment, at uint64) int {
		return cmp.Compare(v.name.first, at)
	})
	if !ok {
		return VerifiedSegment{}, false
	}
	return c.Verified(i)
}

// DropThrough forgets the verified segments a trim (T2, storage step S6)
// unlinked: the leading sealed segments ending at or below anchor, the
// floor, which the cursor's later complete verifications start after. A
// valid cursor stays valid: the remaining verified bytes are unchanged.
// Like every Cursor method it needs the caller's lock.
func (c *Cursor) DropThrough(anchor record.FrameRef) {
	at := anchor.Position.Sequence
	k := 0
	for k < len(c.verified) && c.verified[k].sealed && !c.verified[k].name.open && c.verified[k].name.last <= at {
		delete(c.ids, c.verified[k].id)
		k++
	}
	if k == len(c.verified) && k > 0 {
		// Never drop the tail: Extend resumes from it.
		k--
	}
	c.verified = append([]verifiedSegment(nil), c.verified[k:]...)
	c.options.PreviousSeal = cloneReference(&anchor)
	c.options.Trimmed = true
}

// VerifiedSegments is the number of verified segments.
func (c *Cursor) VerifiedSegments() int {
	if !c.valid {
		return 0
	}
	return len(c.verified)
}

// CheckVerified rereads one verified segment in pieces of at most piece
// bytes and proves its verified range unchanged (task f55 background
// check). before runs before every piece and may wait (pacing, yielding to
// commits) or stop the check by returning an error. A sealed segment must
// keep exactly its size; an unsealed one may only have grown. It needs no
// lock: verified bytes are never rewritten by the writer. A missing file is
// reported as fs.ErrNotExist (the caller decides whether a SEAL publication
// renamed it or a trim removed it); any other difference is ErrPrefixChanged.
func CheckVerified(ctx context.Context, backend Backend, v VerifiedSegment, piece int, before func(context.Context) error) error {
	if piece < 1 {
		return fmt.Errorf("invalid piece size")
	}
	f, err := backend.Open(ctx, v.Name, os.O_RDONLY, 0)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	info, err := backend.Stat(ctx, v.Name)
	if err != nil {
		return err
	}
	if !info.Mode.IsRegular() || info.Size < v.Size || v.Sealed && info.Size != v.Size {
		return fmt.Errorf("%w: %s size %d, verified %d", ErrPrefixChanged, v.Name, info.Size, v.Size)
	}
	digest := sha256.New()
	buffer := make([]byte, min(int64(piece), max(v.Size, 1)))
	for offset := int64(0); offset < v.Size; {
		if err := before(ctx); err != nil {
			return err
		}
		chunk := buffer[:min(int64(len(buffer)), v.Size-offset)]
		n, err := f.ReadAt(ctx, chunk, offset)
		if n != len(chunk) {
			if err == nil || errors.Is(err, io.EOF) {
				return fmt.Errorf("%w: %s short at %d", ErrPrefixChanged, v.Name, offset)
			}
			return err
		}
		_, _ = digest.Write(chunk)
		offset += int64(n)
	}
	if !bytes.Equal(digest.Sum(nil), v.SHA256[:]) {
		return fmt.Errorf("%w: %s content", ErrPrefixChanged, v.Name)
	}
	return nil
}
