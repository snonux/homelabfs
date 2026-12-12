package segment

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// originFrame returns exact creator bytes for sequence n of the fixture stream.
func originFrame(t *testing.T, n uint64) []byte {
	t.Helper()
	r := originFixture()
	r.Sequence = n
	if n > 1 {
		r.Payload = record.NormalFrontier{Stream: r.Stream, Received: n - 1, Durable: n - 1}
	}
	b, err := record.EncodeNormal(r)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func appendOrigin(t *testing.T, s *OriginSource, from, to uint64) [][]byte {
	t.Helper()
	frames := [][]byte{}
	for n := from; n <= to; n++ {
		b := originFrame(t, n)
		if _, err := s.Append(context.Background(), b); err != nil {
			t.Fatalf("append %d: %v", n, err)
		}
		frames = append(frames, b)
	}
	return frames
}

func TestOriginSourceRollsSealedInstancesAndReverifiesOnRestart(t *testing.T) {
	ctx := context.Background()
	for _, mode := range []vfs.LossMode{vfs.Lose, vfs.Keep, vfs.Tear} {
		t.Run(string(rune('0'+mode)), func(t *testing.T) {
			sim, err := vfs.NewSimulator(vfs.Config{DataLoss: mode})
			if err != nil {
				t.Fatal(err)
			}
			stream := originFixture().Stream
			mkdirOrigin(t, sim, stream)
			limit := OriginLimits{Instance: Limits{Segments: 3, Bytes: 64 << 10}, Instances: 4}
			s, err := OpenRollingOriginSource(ctx, sim, stream, limit)
			if err != nil {
				t.Fatal(err)
			}
			frames := appendOrigin(t, s, 1, 8)
			want := []OriginInstance{{Index: 0, First: 1, Last: 3, Sealed: true}, {Index: 1, First: 4, Last: 6, Sealed: true}, {Index: 2, First: 7, Last: 8}}
			assertInstances(t, s.Instances(), want)
			sim.Crash()
			s, err = OpenRollingOriginSource(ctx, sim, stream, limit)
			if err != nil {
				t.Fatal("restart did not re-verify rolled instances", err)
			}
			assertInstances(t, s.Instances(), want)
			for i, b := range frames {
				ref, err := record.NormalReference(b)
				if err != nil {
					t.Fatal(err)
				}
				got, err := s.Read(ctx, ref)
				if err != nil || !bytes.Equal(got, b) {
					t.Fatalf("frame %d changed across rollover restart: %v", i+1, err)
				}
			}
			if _, err := s.Append(ctx, frames[1]); err != nil {
				t.Fatal("identical replay into sealed instance failed", err)
			}
			appendOrigin(t, s, 9, 12)
			if _, err := s.Append(ctx, originFrame(t, 13)); !errors.Is(err, ErrLimit) {
				t.Fatalf("instance count unbounded: %v", err)
			}
		})
	}
}

func assertInstances(t *testing.T, got, want []OriginInstance) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("instances %+v, want %+v", got, want)
	}
	for i := range want {
		g := got[i]
		g.Bytes = 0
		if g != want[i] || got[i].Bytes == 0 {
			t.Fatalf("instance %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestOriginSourceRestartRejectsAlteredSealedInstance(t *testing.T) {
	ctx := context.Background()
	sim, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	stream := originFixture().Stream
	mkdirOrigin(t, sim, stream)
	limit := OriginLimits{Instance: Limits{Segments: 2, Bytes: 64 << 10}}
	s, err := OpenRollingOriginSource(ctx, sim, stream, limit)
	if err != nil {
		t.Fatal(err)
	}
	appendOrigin(t, s, 1, 3)
	name := OriginDirectory(stream) + "/" + originSealName(0)
	f, err := sim.Open(ctx, name, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	seal := make([]byte, originSealSize)
	if _, err := f.ReadAt(ctx, seal, 0); err != nil && !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
	seal[len(seal)-1] ^= 1
	if _, err := f.WriteAt(ctx, seal, 0); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(f.Sync(ctx), f.Close()); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenRollingOriginSource(ctx, sim, stream, limit); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("altered seal digest accepted: %v", err)
	}
}

func TestOriginCursorResumesAtExactRef(t *testing.T) {
	ctx := context.Background()
	sim, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	stream := originFixture().Stream
	mkdirOrigin(t, sim, stream)
	limit := OriginLimits{Instance: Limits{Segments: 2, Bytes: 64 << 10}}
	s, err := OpenRollingOriginSource(ctx, sim, stream, limit)
	if err != nil {
		t.Fatal(err)
	}
	frames := appendOrigin(t, s, 1, 5)
	c, err := s.Cursor(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	drain(t, c, frames)
	more := appendOrigin(t, s, 6, 6)
	drain(t, c, more)
	sim.Crash()
	s, err = OpenRollingOriginSource(ctx, sim, stream, limit)
	if err != nil {
		t.Fatal(err)
	}
	all := append(frames, more...)
	after, err := record.NormalReference(all[2])
	if err != nil {
		t.Fatal(err)
	}
	c, err = s.Cursor(ctx, &after)
	if err != nil {
		t.Fatal(err)
	}
	drain(t, c, all[3:])
	if c.Position() != mustRef(t, all[5]) {
		t.Fatal("cursor position is not the last delivered exact ref")
	}
}

func TestOriginCursorRejectsInexactResume(t *testing.T) {
	ctx := context.Background()
	_, s := rolledOrigin(t, vfs.Config{}, 2, 6)
	after := mustRef(t, originFrame(t, 3))
	bad := after
	bad.SHA256[0] ^= 1
	if _, err := s.Cursor(ctx, &bad); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("cursor resumed at a non-exact ref: %v", err)
	}
	beyond := mustRef(t, originFrame(t, 7))
	if _, err := s.Cursor(ctx, &beyond); err == nil {
		t.Fatal("cursor resumed beyond the verified prefix")
	}
	foreign := after
	foreign.Stream.Epoch++
	if _, err := s.Cursor(ctx, &foreign); err == nil {
		t.Fatal("cursor resumed on a foreign stream")
	}
}

func mustRef(t *testing.T, b []byte) record.NormalRef {
	t.Helper()
	ref, err := record.NormalReference(b)
	if err != nil {
		t.Fatal(err)
	}
	return ref
}

func drain(t *testing.T, c *OriginCursor, want [][]byte) {
	t.Helper()
	for i, b := range want {
		got, ref, err := c.Next(context.Background())
		if err != nil || !bytes.Equal(got, b) || ref != mustRef(t, b) {
			t.Fatalf("cursor frame %d: %v", i, err)
		}
	}
	if _, _, err := c.Next(context.Background()); !errors.Is(err, io.EOF) {
		t.Fatalf("cursor ran past the verified prefix: %v", err)
	}
}

func TestOriginSourcePreservesUncertainSealWrite(t *testing.T) {
	ctx := context.Background()
	sim, err := vfs.NewSimulator(vfs.Config{DataLoss: vfs.Keep, NamespaceLoss: vfs.Keep})
	if err != nil {
		t.Fatal(err)
	}
	stream := originFixture().Stream
	mkdirOrigin(t, sim, stream)
	b := &shortBackend{Backend: sim}
	limit := OriginLimits{Instance: Limits{Segments: 2, Bytes: 64 << 10}}
	s, err := OpenRollingOriginSource(ctx, b, stream, limit)
	if err != nil {
		t.Fatal(err)
	}
	appendOrigin(t, s, 1, 2)
	b.armed = true
	if _, err := s.Append(ctx, originFrame(t, 3)); !errors.Is(err, io.ErrShortWrite) {
		t.Fatal("seal failure not reported", err)
	}
	if _, err := s.Append(ctx, originFrame(t, 3)); !errors.Is(err, io.ErrShortWrite) {
		t.Fatal("uncertain seal retried", err)
	}
	sim.Crash()
	if _, err := OpenRollingOriginSource(ctx, sim, stream, limit); err == nil {
		t.Fatal("partial seal erased or admitted")
	}
	st, err := sim.Stat(ctx, OriginDirectory(stream)+"/"+originSealName(0))
	if err != nil || st.Size != originSealSize/2 {
		t.Fatalf("failed seal evidence changed: %+v %v", st, err)
	}
	if _, err := sim.Stat(ctx, OriginDirectory(stream)+"/"+originName(3)); err == nil {
		t.Fatal("frame written past an unsealed instance")
	}
}
