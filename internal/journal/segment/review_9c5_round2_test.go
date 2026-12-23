package segment

import (
	"bytes"
	"encoding/binary"
	"os"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of 9c5 (code), round 2.

// magicTail is a torn frame of size bytes whose payload is nothing but magics:
// the worst case for C6, which checksums the prefix before every magic.
func magicTail(head []byte, size int) []byte {
	tail := append(bytes.Clone(head[:frameHeader]), bytes.Repeat([]byte(frameMagic), (size-frameHeader)/8+1)...)
	return tail[:size]
}

// TestReviewC6TimeOfTheSearch measures C6 on tails full of magics. 64 KiB is
// the largest frame the service writes; 1 MiB the segment of the daemon and of
// nfsdev. The largest frame the format allows (record.MaxFrame, 8 MiB) is set by
// REVIEW_C6_MAX=1, because it takes long: C6 is quadratic in the tail.
func TestReviewC6TimeOfTheSearch(t *testing.T) {
	_, _, _, frames := tailFixture(t, vfs.Config{})
	sizes := []int{64 << 10, 256 << 10, 1 << 20}
	if os.Getenv("REVIEW_C6_MAX") != "" {
		sizes = append(sizes, record.MaxFrame-1)
	}
	for _, size := range sizes {
		tail := magicTail(frames[3], size)
		start := time.Now()
		err := checkNoWholeFrame(testStream(1), 4, tail)
		t.Logf("%8d bytes, %7d magics: %v (%v)", size, bytes.Count(tail, []byte(frameMagic)), time.Since(start), err)
	}
}

// TestReviewC6EmbeddedJournalKeepsItsCut: an ordinary half frame whose payload
// is a copy of this very journal up to the last whole frame (a file that is
// itself a journal, with every frame's checksum right before the next frame's
// magic) is still half a frame. A false refusal needs a 32-bit checksum match on
// the prefix at one magic. (A copy that holds a frame with the torn sequence or
// a later one is refused, as in round 1: that is the older rule of C6.)
func TestReviewC6EmbeddedJournalKeepsItsCut(t *testing.T) {
	sim, s, name, frames := tailFixture(t, vfs.Config{})
	copyOf := bytes.Join(frames[:3], nil)
	head := bytes.Clone(frames[3][:frameHeader])
	total := uint32(frameExtra + len(copyOf) + 64)
	binary.BigEndian.PutUint32(head[20:], total)
	binary.BigEndian.PutUint32(head[24:], total-frameExtra)
	// The copy lies in the payload; the kill came after it, before the checksum.
	plantTail(t, sim, name, frames, append(head, copyOf...))
	if _, err := inspect(sim, s); err != nil {
		t.Fatalf("a half frame holding a journal is refused: %v", err)
	}
}
