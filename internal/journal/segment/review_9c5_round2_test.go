package segment

import (
	"bytes"
	"encoding/binary"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of 9c5 (code), round 2.

// magicTail is a torn frame of size bytes whose payload is nothing but magics:
// the worst case for the half of C6 that tries frame n as ending at every magic.
func magicTail(head []byte, size int) []byte {
	tail := append(bytes.Clone(head[:frameHeader]), bytes.Repeat([]byte(frameMagic), (size-frameHeader)/8+1)...)
	return tail[:size]
}

// headerTail is a torn frame whose payload is nothing but headers of this stream
// with the torn sequence, each of which claims the rest of the tail: the worst case
// for the other half of C6, which looks for a whole frame at every magic.
func headerTail(head []byte, size int) []byte {
	tail := bytes.Repeat(head[:frameHeader], size/frameHeader+1)[:size]
	for at := frameHeader; at+frameExtra <= size; at += frameHeader {
		binary.BigEndian.PutUint32(tail[at+20:], uint32(size-at))
		binary.BigEndian.PutUint32(tail[at+24:], uint32(size-at-frameExtra))
	}
	return tail
}

// TestReviewC6TimeOfTheSearch measures C6 on the worst tails. 64 KiB is the
// largest frame the service writes; 1 MiB the segment of the daemon and of nfsdev;
// record.MaxFrame the most the format allows. With a checksum of the whole
// prefix at each magic the last size took minutes (task rc5 has the numbers in the
// design). The limit here is far above what the search needs, also with -race on a
// slow host, and far below that.
func TestReviewC6TimeOfTheSearch(t *testing.T) {
	_, _, _, frames := tailFixture(t, vfs.Config{})
	for _, content := range []struct {
		name string
		tail func([]byte, int) []byte
	}{{"magics", magicTail}, {"headers", headerTail}} {
		t.Run(content.name, func(t *testing.T) {
			for _, size := range []int{64 << 10, 256 << 10, 1 << 20, record.MaxFrame - 1} {
				tail := content.tail(frames[3], size)
				start := time.Now()
				err := checkNoWholeFrame(testStream(1), 4, tail)
				took := time.Since(start)
				t.Logf("%8d bytes, %7d magics: %v (%v)", size, bytes.Count(tail, []byte(frameMagic)), took, err)
				if err != nil {
					t.Fatalf("a tail without a whole frame is refused: %v", err)
				}
				if took > 60*time.Second {
					t.Fatalf("%d bytes took %v: the search is quadratic again", size, took)
				}
			}
		})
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
