package segment

import (
	"bytes"
	"encoding/binary"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of 9c5 (code), question 1.

// TestReviewDamagedLastFrameThenPartial pins a gap in C6. Frame 4 is whole and
// was acknowledged; the process then died inside frame 5, so its first bytes
// follow. If both length fields of frame 4 are damaged alike (a correlated
// two-field fault, outside the kill/power/full model), the repair takes frames
// 4 and 5 for one torn frame 4 and plans to cut the acknowledged frame 4. C6 tries
// "the whole tail as one frame" only, not "frame n ends where the next magic
// begins". If C6 learns that, this test must change.
func TestReviewDamagedLastFrameThenPartial(t *testing.T) {
	sim, s, name, frames := tailFixture(t, vfs.Config{})
	acked := bytes.Clone(frames[3])
	by := uint32(2048)
	binary.BigEndian.PutUint32(acked[20:], uint32(len(acked))+by)
	binary.BigEndian.PutUint32(acked[24:], uint32(len(acked))+by-frameExtra)
	partial := resequenced(t, frames[3], 5)[:200] // frame 5, cut off by a kill
	boundary := plantTail(t, sim, name, frames, append(acked, partial...))
	end, err := inspect(sim, s)
	if err != nil {
		t.Fatalf("refused (the gap is closed, update this test): %v", err)
	}
	if end.Boundary != boundary || end.Sequence != 4 || end.Last.Position.Sequence != 3 {
		t.Fatalf("%+v", end.Tail)
	}
	// The plan cuts frame 4, whose payload and checksum are intact.
	if _, err := record.Decode(frames[3]); err != nil || !bytes.Equal(end.Bytes[28:len(frames[3])], frames[3][28:]) {
		t.Fatal("fixture")
	}
}

// TestReviewHeaderThenZeros: a right header, then zeros, in a file shorter than
// the frame, is half a frame ("Not told apart" in As built). The same bytes at
// the frame's full length are refused: the checksum decides there.
func TestReviewHeaderThenZeros(t *testing.T) {
	sim, s, name, frames := tailFixture(t, vfs.Config{})
	last := frames[3]
	short := append(bytes.Clone(last[:frameHeader]), make([]byte, len(last)-frameHeader-1)...)
	plantTail(t, sim, name, frames, short)
	if _, err := inspect(sim, s); err != nil {
		t.Fatalf("shorter than its frame: %v", err)
	}
	full := append(bytes.Clone(last[:frameHeader]), make([]byte, len(last)-frameHeader)...)
	plantTail(t, sim, name, frames, full)
	if _, err := inspect(sim, s); err == nil || errors.Is(err, ErrNoTornTail) {
		t.Fatalf("full length with zeros: %v", err)
	}
}

// TestReviewSingleLengthFlip: one flipped bit in either length field alone is
// refused at every bit (C5), so a single fault cannot make a whole frame look torn.
func TestReviewSingleLengthFlip(t *testing.T) {
	sim, s, name, frames := tailFixture(t, vfs.Config{})
	for _, field := range []int{20, 24} {
		for bit := range 32 {
			b := bytes.Clone(frames[3])
			v := binary.BigEndian.Uint32(b[field:])
			binary.BigEndian.PutUint32(b[field:], v^(1<<bit))
			plantTail(t, sim, name, frames, b)
			if end, err := inspect(sim, s); err == nil {
				t.Fatalf("field %d bit %d: taken as half a frame at %d", field, bit, end.Boundary)
			}
		}
	}
}
