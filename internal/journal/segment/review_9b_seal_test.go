package segment

import (
	"crypto/sha256"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
)

// aside9b is the word of the beginning of seal 1 that an open set aside, beside the copy as it is now.
func aside9b(t *testing.T, s *OriginSource, begins []byte) (uint64, bool) {
	t.Helper()
	next, ok, err := SealAside(t.Context(), fmt.Sprintf("x%020d.%x.partial", 1, sha256.Sum256(begins)), begins, s, false)
	if err != nil {
		t.Fatal(err)
	}
	return next, ok
}

// A seal that was cut off for true, behind an instance that was left early. It is set aside, the same next frame comes again, and more. At no
// point may its beginning name a frame that the origin need not have: only the one it was written for.
func TestReview9bACutEarlySealNamesNoOtherFrame(t *testing.T) {
	for size := range originSealSize {
		sim := keepAll(t)
		stream, limits := originFixture().Stream, roll9a(t)
		mkdirOrigin(t, sim, stream)
		s, err := OpenRollingOriginSource(t.Context(), sim, stream, limits)
		if err != nil {
			t.Fatal(err)
		}
		appendOrigin(t, s, 1, 4)
		begins := s.openSeal().encode()[:size]
		writeRaw(t, sim, OriginDirectory(stream)+"/"+originSealName(1), begins)
		again, end, err := OpenCutCopy(t.Context(), sim, stream, limits, nil)
		if err != nil || end == nil {
			t.Fatal(size, end, err)
		}
		if next, ok := aside9b(t, again, begins); !ok || next != 5 {
			t.Errorf("%d bytes: frame %d %v, want 5", size, next, ok)
		}
		for n := uint64(5); n < 9; n++ {
			appendOrigin(t, again, n, n)
			if next, ok := aside9b(t, again, begins); ok {
				t.Errorf("%d bytes, the copy ends at %d: the seal is said to be for frame %d", size, n, next)
			}
		}
		if again, err = OpenRollingOriginSource(t.Context(), sim, stream, limits); err != nil || again.Next() != 9 {
			t.Fatal(size, err)
		}
	}
}

// Damage: the seal was whole, frames lie behind it, and a fault of the disk shortened it. What does each length give, and does the copy say
// later that its origin had a frame which nobody ever wrote?
func TestReview9bAShortenedEarlySealWithFramesBehindIt(t *testing.T) {
	for _, size := range []int{0, 20, 39, 40, 79} {
		for _, behind := range []uint64{5, 6} { // the instance behind it has one frame, or two
			sim := keepAll(t)
			stream, limits := originFixture().Stream, roll9a(t)
			mkdirOrigin(t, sim, stream)
			s, err := OpenRollingOriginSource(t.Context(), sim, stream, limits)
			if err != nil {
				t.Fatal(err)
			}
			appendOrigin(t, s, 1, behind)
			begins := s.sealed[1].encode()[:size]
			name := OriginDirectory(stream) + "/" + originSealName(1)
			if err := sim.Unlink(t.Context(), name); err != nil {
				t.Fatal(err)
			}
			writeRaw(t, sim, name, begins)
			again, _, err := OpenCutCopy(t.Context(), sim, stream, limits, nil)
			if err != nil {
				t.Logf("%d bytes, %d frames: refused: %v", size, behind, err)
				continue
			}
			for n := uint64(1); n <= behind; n++ {
				if _, _, err := again.readNamed(t.Context(), n); err != nil {
					t.Errorf("frame %d: %v", n, err)
				}
			}
			next, ok := aside9b(t, again, begins)
			t.Logf("%d bytes, %d frames: opens with %+v; it was written for frame 5, and is said to be for frame %d (%v)", size, behind, again.Instances(), next, ok)
			if ok && next != 5 {
				t.Errorf("%d bytes: the copy says that its origin had frame %d, which nobody wrote", size, next)
			}
		}
	}
}

// Without transactions there is no Roll. The install of a checkpoint seals an instance at any size, and a kill can cut that seal.
// The operator's next try is not made, and the frames come one by one.
func TestReview9bACutSealOfAnInstall(t *testing.T) {
	sim, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	stream, limits := originFixture().Stream, OriginLimits{}
	mkdirOrigin(t, sim, stream)
	s, err := OpenRollingOriginSource(t.Context(), sim, stream, limits)
	if err != nil {
		t.Fatal(err)
	}
	appendOrigin(t, s, 1, 2)
	s.openBytes = EarlyInstance // as with 16 MiB in it
	begins := s.openSeal().encode()[:20]
	for n := uint64(3); n < 6; n++ {
		next, ok, err := SealAside(t.Context(), fmt.Sprintf("x%020d.%x.partial", 0, sha256.Sum256(begins)), begins, s, false)
		t.Logf("the copy ends at %d: frame %d %v %v", n-1, next, ok, err)
		if ok && n > 3 {
			t.Errorf("the seal was cut off behind frame 2, and is said to be for frame %d", next)
		}
		appendOrigin(t, s, n, n)
	}
}
