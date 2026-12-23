package segment

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

func scanned(t *testing.T, b Backend, stream record.OriginStream, limit OriginLimits) ([]uint64, error) {
	t.Helper()
	var out []uint64
	err := ScanOriginSource(t.Context(), b, stream, limit, func(ref record.NormalRef, frame []byte) error {
		if got, err := record.NormalReference(frame); err != nil || got != ref {
			t.Fatalf("frame %d: %v", ref.Sequence, err)
		}
		out = append(out, ref.Sequence)
		return nil
	})
	return out, err
}

// A scan visits the complete frames, leaves a torn final one in place and
// refuses damage before it.
func TestScanOriginSource(t *testing.T) {
	sim, stream, partial := tornFixture(t, 3)
	if got, err := scanned(t, sim, stream, OriginLimits{}); err != nil || !slices.Equal(got, []uint64{1, 2, 3}) {
		t.Fatalf("scan: %v %v", got, err)
	}
	assertFrameBytes(t, sim, OriginDirectory(stream)+"/"+originName(4), partial)
	stop := errors.New("stop")
	if err := ScanOriginSource(t.Context(), sim, stream, OriginLimits{}, func(record.NormalRef, []byte) error { return stop }); !errors.Is(err, stop) {
		t.Fatalf("a refused frame: %v", err)
	}
	writeRaw(t, sim, OriginDirectory(stream)+"/"+originName(2), []byte("damaged"))
	if _, err := scanned(t, sim, stream, OriginLimits{}); err == nil {
		t.Fatal("scanned over a damaged frame")
	}
}

// A released prefix is not visited, and a stream without retained frames has
// none.
func TestScanAnchoredOriginSource(t *testing.T) {
	f := newAnchorFixture(t)
	f.writeAnchor(t, f.released(t))
	f.unlinkFrames(t, 1, 6)
	f.unlink(t, originSealName(0), originSealName(1))
	if got, err := scanned(t, f.sim, f.stream, f.limit); err != nil || !slices.Equal(got, []uint64{7, 8, 9}) {
		t.Fatalf("released stream: %v %v", got, err)
	}
	f = newAnchorFixture(t)
	if got, err := scanned(t, f.sim, f.stream, f.limit); err != nil || len(got) != 0 {
		t.Fatalf("empty stream: %v %v", got, err)
	}
	f.writeAnchor(t, f.resynced(t, 10))
	if got, err := scanned(t, f.sim, f.stream, f.limit); err != nil || len(got) != 0 {
		t.Fatalf("empty suffix: %v %v", got, err)
	}
}

// Every stream of one origin is found over journals, epochs, generations and
// configurations; other origins' and volumes' are not, and a foreign name
// fails the listing.
func TestOriginStreams(t *testing.T) {
	sim, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	base := originFixture().Stream
	list := func() ([]record.OriginStream, error) {
		return OriginStreams(context.Background(), sim, base.Cluster, base.Volume, base.Origin)
	}
	if got, err := list(); err != nil || got != nil {
		t.Fatalf("no tree: %v %v", got, err)
	}
	next := func(set func(*record.OriginStream)) record.OriginStream { s := base; set(&s); return s }
	other := record.UUID{15: 0x99}
	want := []record.OriginStream{base, next(func(s *record.OriginStream) { s.Journal = other }), next(func(s *record.OriginStream) { s.Epoch += 5 }),
		next(func(s *record.OriginStream) { s.Generation = other }), next(func(s *record.OriginStream) { s.Configuration = other })}
	for _, s := range append(slices.Clone(want), next(func(s *record.OriginStream) { s.Origin = other }), next(func(s *record.OriginStream) { s.Volume = other })) {
		mkdirAll(t, sim, OriginDirectory(s))
	}
	got, err := list()
	if err != nil || len(got) != len(want) {
		t.Fatalf("%d streams, want %d: %v", len(got), len(want), err)
	}
	for _, s := range want {
		if !slices.Contains(got, s) {
			t.Fatalf("missing %+v", s)
		}
	}
	mkdirAll(t, sim, strings.TrimSuffix(OriginDirectory(base), base.Journal.String())+"stray")
	if _, err := list(); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("a foreign name: %v", err)
	}
}
