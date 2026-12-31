package segment

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"testing"
)

// sealWord is a copy with n frames, three to an instance.
func sealWord(t *testing.T, n uint64) (*OriginSource, *anchorFixture) {
	t.Helper()
	f := newAnchorFixture(t)
	f.limit.Instance.Bytes = 64 << 20 // room for any frame, so that their number decides
	s := f.mustOpen(t)
	f.append(t, s, 1, n)
	return s, f
}

// looked is what a look finds that syncs nothing.
func (f *anchorFixture) looked(t *testing.T) *OriginSource {
	t.Helper()
	s, end, err := LookAtOriginSource(f.ctx, f.sim, f.stream, f.limit)
	if err != nil || end != nil {
		t.Fatal(end, err)
	}
	return s
}

func wantsNext(t *testing.T, what string, next uint64, ok bool, err error, want uint64) {
	t.Helper()
	if err != nil || ok != (want > 0) || ok && next != want {
		t.Errorf("%s: frame %d %v %v, want %d", what, next, ok, err, want)
	}
}

// Only a copy that ends with a seal was sealed for a frame that it has not.
func TestSealedForTheNextFrame(t *testing.T) {
	for _, n := range []uint64{0, 2, 3, 4, 6} {
		s, _ := sealWord(t, n)
		next, ok, err := s.SealedFor(t.Context())
		wantsNext(t, fmt.Sprintf("%d frames", n), next, ok, err, 0)
	}
	s, f := sealWord(t, 6)
	if err := s.sealOpen(t.Context(), s.write); err != nil { // the power goes behind it
		t.Fatal(err)
	}
	next, ok, err := s.SealedFor(t.Context())
	wantsNext(t, "sealed", next, ok, err, 7)
	next, ok, err = f.looked(t).SealedFor(t.Context())
	wantsNext(t, "a look at it", next, ok, err, 7)
}

// The install of a checkpoint seals an instance that is not full. If it stops there, the checkpoint has the next frame all the same. Once
// the anchor is there the copy begins behind the checkpoint, and nobody knows of a frame behind that.
func TestSealedForACheckpoint(t *testing.T) {
	stop := errors.New("stop")
	for point, want := range map[string]uint64{"seal": 3, "anchor": 0} {
		s, f := sealWord(t, 2)
		if _, err := s.InstallResync(f.ctx, f.install(5, func(at string) error {
			if at == point {
				return stop
			}
			return nil
		})); !errors.Is(err, stop) {
			t.Fatal(err)
		}
		next, ok, err := f.looked(t).SealedFor(t.Context())
		wantsNext(t, point, next, ok, err, want)
	}
}

// Each beginning of the seal of the second instance, beside copies of each length.
func TestASealAsideNamesTheFrameBehindIt(t *testing.T) {
	six, _ := sealWord(t, 6)
	seal := six.openSeal().encode()
	for size := range seal {
		begins := seal[:size]
		name := fmt.Sprintf("x%020d.%x.partial", 1, sha256.Sum256(begins))
		for _, x := range []struct {
			frames       uint64
			none, again  bool
			whole, short uint64 // the answer to one that names its last frame, and to one that does not
		}{{frames: 6, whole: 7, short: 7}, {frames: 7}, {frames: 5, whole: 7}, {frames: 3, whole: 7}, {none: true, whole: 7}, {frames: 6, again: true, whole: 7}} {
			var copied *OriginSource
			if !x.none {
				copied, _ = sealWord(t, x.frames)
			}
			want := x.whole
			if size < 40 {
				want = x.short
			}
			next, ok, err := SealAside(t.Context(), name, begins, copied, x.again)
			wantsNext(t, fmt.Sprintf("%d bytes, %+v", size, x), next, ok, err, want)
		}
	}
}

// A seal of another instance says nothing of this one, and one that is not what was set aside is an error, also if only its name says so.
func TestASealAsideOfAnotherPlace(t *testing.T) {
	three, _ := sealWord(t, 3)
	six, _ := sealWord(t, 6)
	seal := six.openSeal().encode()
	named := func(index int, b []byte) string { return fmt.Sprintf("x%020d.%x.partial", index, sha256.Sum256(b)) }
	next, ok, err := SealAside(t.Context(), named(1, seal[:20]), seal[:20], three, false)
	wantsNext(t, "a later one", next, ok, err, 0)
	for _, name := range []string{"s00000000000000000001.00.partial", named(1, seal[:20]) + ".json", "x1.partial", "note"} {
		next, ok, err = SealAside(t.Context(), name, seal[:20], six, false)
		wantsNext(t, name, next, ok, err, 0)
	}
	bad := append([]byte{}, seal[:50]...)
	bad[32] = 0xff
	for name, b := range map[string][]byte{named(1, seal[:20]): seal[:21], named(2, seal[:24]): seal[:24], named(1, seal): seal, named(1, bad): bad, named(1, make([]byte, 9)): make([]byte, 9)} {
		if _, ok, err := SealAside(t.Context(), name, b, six, false); ok || !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: %v %v", name, ok, err)
		}
	}
}

// Whoever asks a copy whose append hangs gives up with its time.
func TestAWordOfASealWaitsNoLongerThanItsAsker(t *testing.T) {
	s, _ := sealWord(t, 3)
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx, end := context.WithCancel(t.Context())
	end()
	if _, _, err := s.SealedFor(ctx); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
	b := s.openSeal().encode()[:9]
	if _, _, err := SealAside(ctx, fmt.Sprintf("x%020d.%x.partial", 0, sha256.Sum256(b)), b, s, false); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
}
