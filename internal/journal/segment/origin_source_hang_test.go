package segment

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/vfs"
)

// hangingReads blocks the open of frame 1 for reading while hung is set.
type hangingReads struct {
	*vfs.Simulator
	hung    atomic.Pointer[chan struct{}]
	entered chan struct{}
}

func (h *hangingReads) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	if c := h.hung.Load(); c != nil && flag == os.O_RDONLY && strings.HasSuffix(name, "/"+originName(1)) {
		h.entered <- struct{}{}
		<-*c
	}
	return h.Simulator.Open(ctx, name, flag, mode)
}

// A read of a durable frame that hangs or is slow holds back no append: the
// frame cannot change, so the read needs no lock. It returns its exact bytes.
func TestHungReadLetsAppendsGoOn(t *testing.T) {
	for name, read := range map[string]func(s *OriginSource, first []byte) ([]byte, error){
		"cursor": func(s *OriginSource, _ []byte) ([]byte, error) {
			c, err := s.Cursor(t.Context(), nil)
			if err != nil {
				return nil, err
			}
			raw, _, err := c.Next(t.Context())
			return raw, err
		},
		"resumed cursor": func(s *OriginSource, first []byte) ([]byte, error) {
			ref := mustRef(t, first)
			_, err := s.Cursor(t.Context(), &ref)
			return first, err
		},
		"exact": func(s *OriginSource, first []byte) ([]byte, error) { return s.Read(t.Context(), mustRef(t, first)) },
		"sealed instance": func(s *OriginSource, first []byte) ([]byte, error) {
			in, err := s.SealedInstance(t.Context(), 0)
			if err != nil {
				return nil, err
			}
			return in.Frames[:len(first)], nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			sim, err := vfs.NewSimulator(vfs.Config{})
			if err != nil {
				t.Fatal(err)
			}
			stream := mustRef(t, originFrame(t, 1)).Stream
			mkdirOrigin(t, sim, stream)
			disk := &hangingReads{Simulator: sim, entered: make(chan struct{}, 8)}
			s, err := OpenRollingOriginSource(t.Context(), disk, stream, OriginLimits{Instance: Limits{Segments: 3, Bytes: 64 << 10}, Instances: 8})
			if err != nil {
				t.Fatal(err)
			}
			frames := appendOrigin(t, s, 1, 4)
			hung := make(chan struct{})
			disk.hung.Store(&hung)
			type result struct {
				raw []byte
				err error
			}
			got := make(chan result, 1)
			go func() { raw, err := read(s, frames[0]); got <- result{raw, err} }()
			<-disk.entered
			appended := make(chan error, 1)
			go func() { _, err := s.Append(t.Context(), originFrame(t, 5)); appended <- err }()
			select {
			case err = <-appended:
			case <-time.After(10 * time.Second):
				t.Error("the append waits for the read")
				close(hung)
				err = <-appended
				hung = nil
			}
			if err != nil {
				t.Fatal(err)
			}
			if hung != nil {
				close(hung)
			}
			if r := <-got; r.err != nil || string(r.raw) != string(frames[0]) {
				t.Fatalf("read %d bytes, %v", len(r.raw), r.err)
			}
		})
	}
}

// failingSyncs fails every directory sync while fail is set.
type failingSyncs struct {
	*vfs.Simulator
	fail error
}

func (f *failingSyncs) SyncDir(ctx context.Context, name string) error {
	if f.fail != nil {
		return f.fail
	}
	return f.Simulator.SyncDir(ctx, name)
}

// A frame that an append wrote whole but could not make durable is on the
// disk, and still no read returns it.
func TestReadsRefuseAFrameThatIsNotDurable(t *testing.T) {
	sim, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	frame := originFrame(t, 1)
	ref := mustRef(t, frame)
	mkdirOrigin(t, sim, ref.Stream)
	disk := &failingSyncs{Simulator: sim}
	s, err := OpenRollingOriginSource(t.Context(), disk, ref.Stream, OriginLimits{Instance: Limits{Segments: 3, Bytes: 64 << 10}, Instances: 8})
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.Cursor(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	disk.fail = errors.New("sync failed")
	if _, err := s.Append(t.Context(), frame); !errors.Is(err, disk.fail) {
		t.Fatal(err)
	}
	if raw, err := s.readFrame(t.Context(), 1); err != nil || string(raw) != string(frame) {
		t.Fatalf("the frame is not on the disk: %v", err)
	}
	if _, err := s.Read(t.Context(), ref); err == nil {
		t.Error("read a frame that is not durable")
	}
	if _, err := s.Cursor(t.Context(), &ref); err == nil {
		t.Error("resumed after a frame that is not durable")
	}
	if _, _, err := c.Next(t.Context()); !errors.Is(err, io.EOF) {
		t.Errorf("the cursor went past the durable frames: %v", err)
	}
}

// A source whose last write is uncertain gives no instance to an archive.
func TestPoisonedSourceGivesNoSealedInstance(t *testing.T) {
	sim, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	stream := mustRef(t, originFrame(t, 1)).Stream
	mkdirOrigin(t, sim, stream)
	s, err := OpenRollingOriginSource(t.Context(), sim, stream, OriginLimits{Instance: Limits{Segments: 3, Bytes: 64 << 10}, Instances: 8})
	if err != nil {
		t.Fatal(err)
	}
	appendOrigin(t, s, 1, 4)
	if _, err := s.SealedInstance(t.Context(), 0); err != nil {
		t.Fatal(err)
	}
	uncertain := errors.New("uncertain write")
	_ = s.poison(uncertain)
	if _, err := s.SealedInstance(t.Context(), 0); !errors.Is(err, uncertain) {
		t.Fatalf("a poisoned source: %v", err)
	}
}

// A trim and its Reopen that finish while a cursor's read hangs take the frame
// away; the cursor then says that it is below the base, as it does without the
// race, and not that a file is missing.
func TestCursorReadBesideATrimIsReleased(t *testing.T) {
	f := newAnchorFixture(t)
	a := f.released(t)
	disk := &hangingReads{Simulator: f.sim, entered: make(chan struct{}, 8)}
	s, err := OpenRollingOriginSource(f.ctx, disk, f.stream, f.limit)
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.Cursor(f.ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	hung := make(chan struct{})
	disk.hung.Store(&hung)
	got := make(chan error, 1)
	go func() { _, _, err := c.Next(f.ctx); got <- err }()
	<-disk.entered
	f.writeAnchor(t, a)
	f.unlinkFrames(t, 1, 6)
	f.unlink(t, originSealName(0), originSealName(1))
	err = s.Reopen(f.ctx)
	close(hung)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-got; !errors.Is(err, ErrReleased) {
		t.Fatalf("read beside a trim: %v", err)
	}
}
