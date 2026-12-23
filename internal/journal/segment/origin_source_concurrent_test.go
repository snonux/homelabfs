package segment

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Readers beside an appender, and sharing one cursor, get every durable frame
// once, with its exact bytes and never early. Under -race this also shows that
// the bounds and the cursor's place are read under their mutexes.
func TestReadsBesideAppends(t *testing.T) {
	const total = 90
	sim, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	frames, refs := make([][]byte, total+1), make([]record.NormalRef, total+1)
	for n := 1; n <= total; n++ {
		frames[n] = originFrame(t, uint64(n))
		refs[n] = mustRef(t, frames[n])
	}
	mkdirOrigin(t, sim, refs[1].Stream)
	s, err := OpenRollingOriginSource(t.Context(), sim, refs[1].Stream, OriginLimits{Instance: Limits{Segments: 3, Bytes: 64 << 10}, Instances: 64})
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.Cursor(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancelCause(t.Context()) // the first failure ends all
	defer cancel(nil)
	var started, durable atomic.Int64 // appends begun and done
	var seen [total + 1]atomic.Int64
	var wg sync.WaitGroup
	run := func(f func() error) {
		wg.Go(func() {
			if err := f(); err != nil {
				cancel(err)
			}
		})
	}
	run(func() error {
		for n := 1; n <= total; n++ {
			started.Store(int64(n))
			if _, err := s.Append(ctx, frames[n]); err != nil {
				return err
			}
			durable.Store(int64(n))
		}
		return nil
	})
	for range 2 {
		run(func() error { // one shared cursor
			for ctx.Err() == nil && c.Position().Sequence < total {
				raw, ref, err := c.Next(ctx)
				if errors.Is(err, io.EOF) {
					runtime.Gosched()
					continue
				}
				if err != nil {
					return err
				}
				if n := ref.Sequence; int64(n) > started.Load() || ref != refs[n] || !bytes.Equal(raw, frames[n]) || seen[n].Add(1) != 1 {
					return fmt.Errorf("the cursor gave %+v early, changed or twice", ref)
				}
			}
			return nil
		})
	}
	run(func() error { // the newest durable frame, by its reference
		for ctx.Err() == nil && durable.Load() < total {
			n := durable.Load()
			if n == 0 {
				runtime.Gosched()
				continue
			}
			if raw, err := s.Read(ctx, refs[n]); err != nil || !bytes.Equal(raw, frames[n]) {
				return fmt.Errorf("frame %d: %d bytes, %w", n, len(raw), err)
			}
		}
		return nil
	})
	wg.Wait()
	if err := context.Cause(ctx); err != nil {
		t.Fatal(err)
	}
	for n := 1; n <= total; n++ {
		if seen[n].Load() != 1 {
			t.Fatalf("frame %d was given %d times", n, seen[n].Load())
		}
	}
}
