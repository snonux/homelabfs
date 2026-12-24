package segment

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"math/rand/v2"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Task rc5: C6 takes its checksums from sums of the tail's beginnings.

// TestTailSumsAreTheChecksums compares every kind of sum with crc32 over the bytes
// themselves: all short stretches, those around the kept sums, and random ones.
func TestTailSumsAreTheChecksums(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	tail := make([]byte, 5*sumEvery+17)
	for i := range tail {
		tail[i] = byte(r.Uint32())
	}
	head := []byte("another beginning")
	sums := sumTail(tail)
	check := func(from, end int) {
		t.Helper()
		if got, want := sums.between(from, end), crc32.Checksum(tail[from:end], castagnoli); got != want {
			t.Fatalf("bytes %d to %d: %08x, want %08x", from, end, got, want)
		}
		if end < len(head) {
			return
		}
		other := append(bytes.Clone(head), tail[len(head):end]...)
		if got, want := sums.replaced(head, end), crc32.Checksum(other, castagnoli); got != want {
			t.Fatalf("another head and bytes to %d: %08x, want %08x", end, got, want)
		}
	}
	for end := range 300 {
		for from := range end + 1 {
			check(from, end)
		}
	}
	for at := sumEvery; at < len(tail); at += sumEvery {
		for _, d := range []int{-1, 0, 1} {
			check(0, at+d)
			check(at+d, len(tail))
			check(at+d, at+d)
		}
	}
	for range 5000 {
		end := r.IntN(len(tail) + 1)
		check(r.IntN(end+1), end)
	}
	if empty := sumTail(nil); empty.before(0) != 0 {
		t.Fatal("the sum of nothing is not 0")
	}
}

// TestInspectTailFindsAWholeFrameAnywhere (C6): a whole frame n in a tail of several
// kept sums is found at every distance from them, both as an inner frame and as the
// damaged frame n itself, in a tail that is otherwise full of magics or of headers.
func TestInspectTailFindsAWholeFrameAnywhere(t *testing.T) {
	_, s, _, frames := tailFixture(t, vfs.Config{})
	whole := frames[3]
	for _, fill := range []func([]byte, int) []byte{magicTail, headerTail} {
		tail := fill(whole, 3*sumEvery+200)
		if err := checkNoWholeFrame(s, 4, tail); err != nil {
			t.Fatalf("without a whole frame: %v", err)
		}
		for at := frameHeader; at+len(whole) <= len(tail); at += 7 {
			b := bytes.Clone(tail)
			copy(b[at:], whole)
			requireRefusal(t, checkNoWholeFrame(s, 4, b), 6)
			b[at+len(whole)-1] ^= 1
			if err := checkNoWholeFrame(s, 4, b); err != nil {
				t.Fatalf("a damaged frame at %d: %v", at, err)
			}
		}
		for end := frameExtra; end+len(frameMagic) <= len(tail); end += 7 {
			b := bytes.Clone(tail)
			sealAt(b, end)
			copy(b[end:], frameMagic)
			requireRefusal(t, checkNoWholeFrame(s, 4, b), 6)
			b[end-1] ^= 1
			if err := checkNoWholeFrame(s, 4, b); err != nil {
				t.Fatalf("a damaged end at %d: %v", end, err)
			}
		}
	}
}

// TestInspectTailRefusesUndecodableFrame (C6): an inner frame of this stream with its
// right checksum refuses also if record.Decode does not take it, here for its kind.
func TestInspectTailRefusesUndecodableFrame(t *testing.T) {
	_, s, _, frames := tailFixture(t, vfs.Config{})
	inner := bytes.Clone(frames[3])
	binary.BigEndian.PutUint16(inner[14:], 0xffff)
	binary.BigEndian.PutUint32(inner[len(inner)-4:], crc32.Checksum(inner[:len(inner)-4], castagnoli))
	if _, err := record.Decode(inner); err == nil {
		t.Fatal("the frame can be decoded")
	}
	tail := magicTail(frames[3], 3*sumEvery)
	copy(tail[sumEvery+5:], inner)
	requireRefusal(t, checkNoWholeFrame(s, 4, tail), 6)
}

// sealAt gives the first end bytes of tail the checksum of a frame of that length,
// while its length fields say something else.
func sealAt(tail []byte, end int) {
	frame := bytes.Clone(tail[:end-4])
	binary.BigEndian.PutUint32(frame[20:], uint32(end))
	binary.BigEndian.PutUint32(frame[24:], uint32(end-frameExtra))
	binary.BigEndian.PutUint32(tail[end-4:], crc32.Checksum(frame, castagnoli))
}
