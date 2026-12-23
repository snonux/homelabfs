package segment

import (
	"errors"
	"io/fs"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

func wantFrame(t *testing.T, b Backend, ref record.NormalRef, want bool) {
	t.Helper()
	if got, err := HasOriginFrame(t.Context(), b, ref); err != nil || got != want {
		t.Fatalf("frame %d: %v %v, want %v", ref.Sequence, got, err, want)
	}
}

// Only the exact complete frame is there: not a torn one, not one past the
// end, not another one at its position, and none without a directory.
func TestHasOriginFrame(t *testing.T) {
	sim, stream, _ := tornFixture(t, 3)
	ref := func(n uint64) record.NormalRef {
		r, err := record.NormalReference(tornFrame(t, n))
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	for n := uint64(1); n <= 5; n++ {
		wantFrame(t, sim, ref(n), n <= 3)
	}
	other := ref(2)
	other.SHA256[0] ^= 1
	wantFrame(t, sim, other, false)
	other = ref(2)
	other.Stream.Journal = record.UUID{15: 0x99}
	wantFrame(t, sim, other, false)

	dir := OriginDirectory(stream) + "/"
	writeRaw(t, sim, dir+originName(2), []byte("damaged"))
	if _, err := HasOriginFrame(t.Context(), sim, ref(2)); err == nil {
		t.Fatal("a damaged frame has an answer")
	}
	wantFrame(t, sim, ref(3), true) // its own file is enough
	if err := sim.Unlink(t.Context(), dir+originName(2)); err != nil {
		t.Fatal(err)
	}
	if _, err := HasOriginFrame(t.Context(), sim, ref(2)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a removed file: %v", err)
	}
}

// A position that a trim went past has no answer.
func TestHasOriginFrameBelowTheAnchor(t *testing.T) {
	f := newAnchorFixture(t)
	f.writeAnchor(t, f.released(t))
	low, high := f.ref(t, 6), f.ref(t, 9)
	f.unlinkFrames(t, 1, 6)
	f.unlink(t, originSealName(0), originSealName(1))
	if _, err := HasOriginFrame(t.Context(), f.sim, low); err == nil {
		t.Fatal("a released frame has an answer")
	}
	wantFrame(t, f.sim, high, true)
}
