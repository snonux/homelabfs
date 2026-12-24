package segment

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

// Tests for the review of gc5 on a full ZFS dataset (B1, N1 to N3): the start
// whose truncate failed, a second writer, a truncate that never returns, and
// the log lines.

// owedStart leaves a cut half frame that is not durable and starts again on the
// still full dataset, J0 first, so that the start owes its truncate.
func owedStart(t *testing.T, z *zfsFull, s Stream) *Writer {
	t.Helper()
	w, _, _ := fullWriter(t, z, s, 3, false)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return startAgain(t, z, s)
}

func startAgain(t *testing.T, z *zfsFull, s Stream) *Writer {
	t.Helper()
	if _, err := SyncAfter(context.Background(), z, s, defaultLimits(Limits{}), 0); err != nil {
		t.Fatal(err)
	}
	return mustWriter(t, z, s, z.options(s, 50))
}

// TestOwedTruncateComesFirst (B1): room comes back after the start, one step
// writes the first frame, and the power fails at once. Whatever that frame is,
// the half frame's rest may not follow it.
func TestOwedTruncateComesFirst(t *testing.T) {
	for name, step := range map[string]func(*testing.T, *Writer, Stream){
		"record": func(t *testing.T, w *Writer, s Stream) { mustAppend(t, w, s) },
		"seal": func(t *testing.T, w *Writer, _ Stream) {
			if err := w.Seal(context.Background()); err != nil {
				t.Fatal(err)
			}
		},
		"rotation": func(t *testing.T, w *Writer, s Stream) {
			// As large as a segment takes: with the first record it does not fit.
			size := int(w.opts.MaximumBytes) - sealBytes - w.successorOpenBytes()
			if _, err := w.Append(context.Background(), sized(t, w, s, size)); err != nil {
				t.Fatal(err)
			}
			if len(w.segments) != 2 {
				t.Fatalf("fixture: %d segments, want a rotation", len(w.segments))
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := testStream(1)
				z := newZFSFull(t, s)
				z.maximum = 1 << 20
				w := owedStart(t, z, s)
				if w.owed == nil {
					t.Fatal("fixture: the start owes nothing")
				}
				z.setQuota(false, 0)
				step(t, w, s)
				want := readAll(t, z, s)
				z.powerLoss(t)
				_ = w.Close()
				requireOpens(t, z, s, want)
			})
		})
	}
}

// TestNewSegmentOwesNothing (B1): the write that failed was the OPEN after a
// SEAL. The start removes that file, and the next OPEN goes to a new one.
func TestNewSegmentOwesNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := testStream(1)
		z := newZFSFull(t, s)
		w := mustWriter(t, z, s, z.options(s, 10))
		mustAppend(t, w, s)
		if err := w.Seal(context.Background()); err != nil {
			t.Fatal(err)
		}
		z.setQuota(true, 0)
		if _, err := w.Append(context.Background(), testRecord(s)); !errors.Is(err, syscall.EDQUOT) {
			t.Fatalf("append: %v, want EDQUOT", err)
		}
		_ = w.Close()
		w = startAgain(t, z, s)
		if w.owed != nil || w.file != nil {
			t.Fatalf("the start owes %v for a sealed stream", w.owed)
		}
		z.setQuota(false, 0)
		mustAppend(t, w, s)
		want := readAll(t, z, s)
		z.powerLoss(t)
		_ = w.Close()
		requireOpens(t, z, s, want)
	})
}

// TestNotReadyIsNoFailure (B1): while the dataset stays full, Ready, Append and
// Seal refuse with its error, write nothing and leave the writer usable.
func TestNotReadyIsNoFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := testStream(1)
		z := newZFSFull(t, s)
		w := owedStart(t, z, s)
		before := z.contents(w.path)
		_, appended := w.Append(context.Background(), testRecord(s))
		for _, err := range []error{w.Ready(context.Background()), appended, w.Seal(context.Background())} {
			if !errors.Is(err, ErrNotReady) || !errors.Is(err, syscall.EDQUOT) {
				t.Errorf("%v, want ErrNotReady and EDQUOT", err)
			}
		}
		if _, ok := w.End(); !ok || !bytes.Equal(before, z.contents(w.path)) {
			t.Error("the refusal failed the writer or changed the file")
		}
		z.setQuota(false, 0)
		if err := w.Ready(context.Background()); err != nil {
			t.Fatal(err)
		}
		mustAppend(t, w, s)
		calls := z.truncates
		mustAppend(t, w, s)
		if z.truncates != calls {
			t.Error("a later append truncates again")
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
	})
}

// TestUndoLeavesASecondWriterAlone (N1): the failed writer is still open, a
// second one appends. The first one's repetition must not cut that frame.
func TestUndoLeavesASecondWriterAlone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := testStream(1)
		z := newZFSFull(t, s)
		first, _, _ := fullWriter(t, z, s, 3, false)
		z.setQuota(false, 0)
		second := mustWriter(t, z, s, z.options(s, 50))
		mustAppend(t, second, s)
		want := z.contents(second.path)
		<-first.redo.done
		if got := z.contents(second.path); !bytes.Equal(got, want) {
			t.Errorf("%d bytes left of %d", len(got), len(want))
		}
		if !hasLine(z, "another writer changed the file") {
			t.Errorf("no line says why the undo ended: %q", z.lines)
		}
		if err := errors.Join(first.Close(), second.Close()); err != nil {
			t.Fatal(err)
		}
	})
}

// TestCloseDoesNotWaitForASuspendedPool (N2): the last try does not return.
// Close gives up after undoStop and holds no lock meanwhile; the descriptor is
// closed only when the call has returned.
func TestCloseDoesNotWaitForASuspendedPool(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := testStream(1)
		z := newZFSFull(t, s)
		w, _, _ := fullWriter(t, z, s, 3, false)
		z.hang = make(chan struct{})
		start := time.Now()
		closed := make(chan error, 2)
		go func() { closed <- w.Close() }()
		go func() { closed <- w.Close() }()
		synctest.Wait()
		w.Usage()
		w.End()
		if waited := time.Since(start); waited != 0 {
			t.Errorf("Usage and End waited %v for Close", waited)
		}
		for range 2 {
			if err := <-closed; !errors.Is(err, ErrUndoRunning) {
				t.Errorf("close: %v, want ErrUndoRunning", err)
			}
		}
		if waited := time.Since(start); waited < time.Second || waited > 10*time.Second {
			t.Errorf("Close waited %v, want some seconds", waited)
		}
		if _, err := w.file.ReadAt(context.Background(), make([]byte, 1), 0); err != nil {
			t.Errorf("the file is closed under the running truncate: %v", err)
		}
		close(z.hang)
		<-w.redo.done
		synctest.Wait()
		if _, err := w.file.ReadAt(context.Background(), make([]byte, 1), 0); err == nil {
			t.Error("the file is still open after the truncate returned")
		}
	})
}

// TestAbandonedUndoCutsNoMore (N2): Close gave up while the look at the file
// hung. When that returns, a later writer may be at work: no truncate.
func TestAbandonedUndoCutsNoMore(t *testing.T) {
	s := testStream(1)
	z := newZFSFull(t, s)
	w := mustWriter(t, z, s, z.options(s, 10))
	mustAppend(t, w, s)
	r := &redoing{gone: make(chan struct{}), fs: z, file: w.file, path: w.path, size: w.state.offset, seen: w.state.offset}
	close(r.gone)
	calls := z.truncates
	if again, err := r.try(context.Background()); again || !errors.Is(err, ErrUndoRunning) || z.truncates != calls {
		t.Errorf("again %v, %v, %d truncates", again, err, z.truncates-calls)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
}

// TestUndoIsLogged (N3): put off, and then either durable or given up.
func TestUndoIsLogged(t *testing.T) {
	for _, durable := range []bool{true, false} {
		synctest.Test(t, func(t *testing.T) {
			s := testStream(1)
			z := newZFSFull(t, s)
			w, _, _ := fullWriter(t, z, s, 3, false)
			if len(z.lines) != 1 || !hasLine(z, "is put off: "+syscall.EDQUOT.Error()) {
				t.Fatalf("after the failure: %q", z.lines)
			}
			want := "is durable after"
			if !durable {
				want = "given up after"
				if err := w.Close(); err != nil { // its last try finds no room
					t.Fatal(err)
				}
			}
			<-w.redo.done
			if len(z.lines) != 2 || !hasLine(z, want) {
				t.Errorf("at the end: %q, want %q", z.lines, want)
			}
			if err := w.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func hasLine(z *zfsFull, part string) bool {
	z.mu.Lock()
	defer z.mu.Unlock()
	return slices.ContainsFunc(z.lines, func(l string) bool { return strings.Contains(l, part) })
}
