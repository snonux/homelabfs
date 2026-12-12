package segment

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
)

// rolledOrigin writes frames 1..frames with perInstance frames per instance.
func rolledOrigin(t *testing.T, cfg vfs.Config, perInstance int, frames uint64) (*vfs.Simulator, *OriginSource) {
	t.Helper()
	sim, err := vfs.NewSimulator(cfg)
	if err != nil {
		t.Fatal(err)
	}
	stream := originFixture().Stream
	mkdirOrigin(t, sim, stream)
	s, err := OpenRollingOriginSource(context.Background(), sim, stream, rollLimit(perInstance))
	if err != nil {
		t.Fatal(err)
	}
	appendOrigin(t, s, 1, frames)
	return sim, s
}

func rollLimit(perInstance int) OriginLimits {
	return OriginLimits{Instance: Limits{Segments: perInstance, Bytes: 64 << 10}}
}

// rewriteSeal decodes seal index, applies mutate and writes it back in place.
func rewriteSeal(t *testing.T, sim *vfs.Simulator, index int, mutate func(*originSeal)) {
	t.Helper()
	ctx := context.Background()
	f, err := sim.Open(ctx, OriginDirectory(originFixture().Stream)+"/"+originSealName(index), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	b := make([]byte, originSealSize)
	if _, err := f.ReadAt(ctx, b, 0); err != nil && !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
	seal, err := decodeOriginSeal(b)
	if err != nil {
		t.Fatal(err)
	}
	mutate(&seal)
	if _, err := f.WriteAt(ctx, seal.encode(), 0); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(f.Sync(ctx), f.Close()); err != nil {
		t.Fatal(err)
	}
}

func TestOriginSealEncodingSize(t *testing.T) {
	if n := len(originSeal{}.encode()); n != originSealSize || originSealSize != 80 {
		t.Fatalf("seal encodes to %d bytes, originSealSize %d, spec says 80", n, originSealSize)
	}
}

func TestOriginSourceRestartRejectsSealPastLastFrame(t *testing.T) {
	sim, _ := rolledOrigin(t, vfs.Config{}, 2, 3)
	rewriteSeal(t, sim, 0, func(s *originSeal) { s.last = 5 })
	_, err := OpenRollingOriginSource(context.Background(), sim, originFixture().Stream, rollLimit(2))
	if !errors.Is(err, ErrCorrupt) {
		t.Fatalf("seal beyond the last frame accepted: %v", err)
	}
}

func TestOriginSourceRestartRejectsSealWithWrongBytes(t *testing.T) {
	sim, _ := rolledOrigin(t, vfs.Config{}, 2, 3)
	rewriteSeal(t, sim, 0, func(s *originSeal) { s.bytes++ })
	_, err := OpenRollingOriginSource(context.Background(), sim, originFixture().Stream, rollLimit(2))
	if !errors.Is(err, ErrCorrupt) {
		t.Fatalf("seal with wrong bytes and correct digest accepted: %v", err)
	}
}

func TestOriginSourceRejectsSealCountAtInstanceBound(t *testing.T) {
	sim, _ := rolledOrigin(t, vfs.Config{}, 2, 3)
	stream := originFixture().Stream
	if _, err := OpenOriginSource(context.Background(), sim, stream, Limits{}); !errors.Is(err, ErrLimit) {
		t.Fatalf("single-instance opener admitted a rolled directory: %v", err)
	}
	sim, _ = rolledOrigin(t, vfs.Config{}, 2, 5)
	limit := rollLimit(2)
	limit.Instances = 2
	if _, err := OpenRollingOriginSource(context.Background(), sim, stream, limit); !errors.Is(err, ErrLimit) {
		t.Fatalf("directory with as many seals as the instance bound admitted: %v", err)
	}
}

// syncRecorder records every file name whose descriptor is synced.
type syncRecorder struct {
	Backend
	mu     sync.Mutex
	synced map[string]int
}

type recordedFile struct {
	vfs.File
	name string
	rec  *syncRecorder
}

func (b *syncRecorder) Open(ctx context.Context, name string, flags int, mode fs.FileMode) (vfs.File, error) {
	f, err := b.Backend.Open(ctx, name, flags, mode)
	if err != nil {
		return nil, err
	}
	return &recordedFile{File: f, name: name, rec: b}, nil
}

func (f *recordedFile) Sync(ctx context.Context) error {
	f.rec.mu.Lock()
	f.rec.synced[f.name]++
	f.rec.mu.Unlock()
	return f.File.Sync(ctx)
}

func (f *recordedFile) Stat(ctx context.Context) (vfs.Info, error) {
	st, ok := f.File.(vfs.Statter)
	if !ok {
		return vfs.Info{}, errors.New("no descriptor metadata")
	}
	return st.Stat(ctx)
}

func TestOriginSourceRestartResyncsSeals(t *testing.T) {
	sim, _ := rolledOrigin(t, vfs.Config{}, 2, 5)
	rec := &syncRecorder{Backend: sim, synced: map[string]int{}}
	if _, err := OpenRollingOriginSource(context.Background(), rec, originFixture().Stream, rollLimit(2)); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		if rec.synced[OriginDirectory(originFixture().Stream)+"/"+originSealName(i)] == 0 {
			t.Fatalf("seal %d not resynced on restart: %v", i, rec.synced)
		}
	}
	for name := range rec.synced {
		if strings.HasSuffix(name, originName(1)) {
			t.Fatal("sealed-instance frame resynced", name)
		}
	}
}
