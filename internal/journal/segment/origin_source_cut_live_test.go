package segment

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

// The power goes at each step of the real appends of frames 4, 5 and 6, of which the fifth seals an instance first. What is found then is
// whole or a cut end, and in no case is a frame whose append returned the cut one: a takeover rests on that (task ad5, T15).
func TestAnAppendThatReturnedLeavesNoCutEnd(t *testing.T) {
	stream := originFixture().Stream
	var told uint64
	found := map[bool]int{} // of a seal, or of a frame
	vfstest.Sweep(t, func(t *testing.T, c *vfstest.Cut) {
		ownDisk(t, c.Simulator, 3, "", nil)
	}, func(t *testing.T, c *vfstest.Cut) error {
		told = 3
		s, err := OpenRollingOriginSource(t.Context(), c, stream, rollLimit(2))
		for n := uint64(4); n <= 6 && err == nil; n++ {
			if _, err = s.Append(t.Context(), originFrame(t, n)); err == nil {
				told = n
			}
		}
		return err
	}, func(t *testing.T, c *vfstest.Cut) {
		end, err := FindOwnCutEnd(t.Context(), c.Simulator, stream, rollLimit(2))
		if err != nil {
			t.Fatal(err)
		}
		next := uint64(0)
		if end != nil {
			next = end.Sequence
			found[end.Seal]++
		} else if s, err := OpenRollingOriginSource(t.Context(), c.Simulator, stream, rollLimit(2)); err != nil {
			t.Fatal(err)
		} else {
			next = s.Next()
		}
		if next <= told {
			t.Fatalf("frame %d is not there, and the append of %d returned", next, told)
		}
	})
	if found[true] == 0 || found[false] == 0 {
		t.Fatalf("no cut end of each kind: %v", found)
	}
}

// Only what is surely the frame of a launch of this node says who wrote it.
func TestTheCreatorOfACutEnd(t *testing.T) {
	frame := originFrame(t, 4)
	ref, err := record.NormalReference(frame)
	if err != nil {
		t.Fatal(err)
	}
	other := append([]byte(nil), frame...)
	other[frameCreatorAt] ^= 1
	for _, c := range []struct {
		bytes []byte
		known bool
		err   error
	}{{frame[:frameCreatorAt+31], false, nil}, {frame[:frameCreatorAt+32], true, nil}, {other[:frameCreatorAt+32], false, ErrNotCutOff}} {
		sim := keepAll(t)
		stream := ownDisk(t, sim, 3, originName(4), c.bytes)
		end, err := FindOwnCutEnd(t.Context(), sim, stream, rollLimit(2))
		if err != nil {
			t.Fatal(err)
		}
		if l, known, err := end.Creator(); known != c.known || !errors.Is(err, c.err) || known && l != ref.Creator {
			t.Errorf("%d bytes: %v, %v, %v", len(c.bytes), l, known, err)
		}
	}
}

// A disk that kept only some of what was written, or that lost what it had synced: only a file that is too short passes. A file of the
// full length is damage, as an append that returned leaves such a one, whatever its bytes are.
func TestAFrameOfFullLengthIsNoCutEnd(t *testing.T) {
	frame := originFrame(t, 4)
	for name, spoil := range map[string]func(b []byte){
		"a bad last byte":   func(b []byte) { b[len(b)-1] ^= 1 },
		"a tail of zeros":   func(b []byte) { clear(b[len(b)/2:]) },
		"all zeros":         func(b []byte) { clear(b) },
		"a sector of zeros": func(b []byte) { clear(b[:min(len(b), 512)]) },
	} {
		b := append([]byte(nil), frame...)
		spoil(b)
		for _, whole := range []uint64{3, 5} { // at the end, and with frames behind it
			sim, err := vfs.NewSimulator(vfs.Config{})
			if err != nil {
				t.Fatal(err)
			}
			stream := ownDisk(t, sim, whole, "", nil)
			writeRaw(t, sim, OriginDirectory(stream)+"/"+originName(4), b)
			if end, err := FindOwnCutEnd(t.Context(), sim, stream, rollLimit(2)); end != nil || err == nil {
				t.Errorf("%s, %d frames: %+v, %v", name, whole, end, err)
			}
		}
	}
	for size := range frame { // a frame that is short with another one behind it
		sim := keepAll(t)
		stream := ownDisk(t, sim, 5, "", nil)
		writeRaw(t, sim, OriginDirectory(stream)+"/"+originName(4), frame[:size])
		if end, err := FindOwnCutEnd(t.Context(), sim, stream, rollLimit(2)); end != nil || err == nil {
			t.Fatalf("%d bytes: %+v, %v", size, end, err)
		}
	}
}
