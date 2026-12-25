package segment

import (
	"context"
	"errors"
	"io"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Task 9d5, slice 6c5b, condition 4: the copy opens without its cut last frame, which keeps
// its place until the whole frame has come.
func TestOpenHeldCopy(t *testing.T) {
	ctx := context.Background()
	sim, stream, partial := tornFixture(t, 2)
	name := OriginDirectory(stream) + "/" + originName(3)
	s, torn, err := OpenHeldCopy(ctx, sim, stream, OriginLimits{})
	if err != nil {
		t.Fatal(err)
	}
	if s.Next() != 3 || torn.Sequence != 3 || torn.Length != uint64(len(partial)) {
		t.Fatalf("next %d, held %+v", s.Next(), torn)
	}
	if _, err := s.Append(ctx, tornFrame(t, 3)); !errors.Is(err, ErrTornRefused) {
		t.Fatalf("a frame over the cut one: %v", err)
	}
	for _, other := range []uint64{2, 4} {
		if _, _, err := ReleaseHeldFrame(ctx, sim, OriginLimits{}, torn, tornFrame(t, other)); !errors.Is(err, ErrOtherFrame) {
			t.Fatalf("frame %d for frame 3: %v", other, err)
		}
	}
	assertFrameBytes(t, sim, name, partial)
	s, cut, err := ReleaseHeldFrame(ctx, sim, OriginLimits{}, torn, tornFrame(t, 3))
	if err != nil {
		t.Fatal(err)
	}
	if cut.TornTail != torn || cut.Seal {
		t.Fatalf("%+v", cut)
	}
	assertFrameBytes(t, sim, cut.Path, partial)
	if _, err := s.Append(ctx, tornFrame(t, 3)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := OpenHeldCopy(ctx, sim, stream, OriginLimits{}); !errors.Is(err, ErrTornRefused) {
		t.Fatalf("a whole copy: %v", err)
	}
}

// onePerPage lists a directory one name at a time.
type onePerPage struct{ Backend }

func (b onePerPage) OpenDir(ctx context.Context, name string) (vfs.Dir, error) {
	d, err := b.Backend.OpenDir(ctx, name)
	return oneName{d}, err
}

type oneName struct{ vfs.Dir }

func (d oneName) ReadDir(ctx context.Context, _ int) ([]vfs.Entry, error) {
	return d.Dir.ReadDir(ctx, 1)
}

// The hidden name may be the only one of a page, and that is not the end of the directory.
func TestHiddenNameAloneInAPage(t *testing.T) {
	ctx := context.Background()
	sim, stream, _ := tornFixture(t, 3)
	for n := range uint64(4) {
		d, err := withoutFile{onePerPage{sim}, OriginDirectory(stream), originName(n + 1)}.OpenDir(ctx, OriginDirectory(stream))
		if err != nil {
			t.Fatal(err)
		}
		seen := 0
		for {
			entries, err := d.ReadDir(ctx, 64)
			seen += len(entries)
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil || len(entries) == 0 {
				t.Fatalf("without %d: an empty page, %v", n+1, err)
			}
		}
		if seen != 3 {
			t.Fatalf("without %d: %d names", n+1, seen)
		}
	}
}

// Only the word about a frame behind the end is ErrCutConfirmed, whatever the order.
func TestCutConfirmedOnlyForALoss(t *testing.T) {
	ctx := context.Background()
	sim, stream, _ := tornFixture(t, 2)
	ref := func(b []byte) record.NormalRef {
		r, err := record.NormalReference(b)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	behind, wrong := ref(tornFrame(t, 3)), ref(tornFrame(t, 2))
	wrong.SHA256[0] ^= 1
	for _, c := range []struct {
		words []record.NormalRef
		lost  bool
	}{{[]record.NormalRef{behind}, true}, {[]record.NormalRef{behind, wrong}, false}, {[]record.NormalRef{wrong, behind}, false}, {[]record.NormalRef{wrong}, false}} {
		_, _, err := OpenCutCopy(ctx, sim, stream, OriginLimits{}, func(context.Context) ([]record.NormalRef, error) { return c.words, nil })
		if !errors.Is(err, ErrNotCutOff) || errors.Is(err, ErrCutConfirmed) != c.lost {
			t.Errorf("%d words, lost %v: %v", len(c.words), c.lost, err)
		}
	}
}
