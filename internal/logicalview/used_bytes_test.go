package logicalview_test

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/logicalview"
)

func usedBytes(t *testing.T, v *logicalview.Store) uint64 {
	t.Helper()
	n, known := v.UsedBytes()
	if !known || n == 0 {
		t.Fatalf("used bytes: %d, %v", n, known)
	}
	return n
}

// The used bytes are those of the visible files, and exactly what a write compares with the
// limit: a view with that many takes the same write, and one with a byte less refuses it.
func TestUsedBytesAreWhatTheLimitCounts(t *testing.T) {
	data := bytes.Repeat([]byte("x"), 3000)
	f := newViewFixture(t)
	first := usedBytes(t, f.view)
	e := f.selectStage(t, f.stage(t, 50, data))
	if n := usedBytes(t, f.view); n != first {
		t.Fatalf("a write that nobody sees counts: %d, not %d", n, first)
	}
	if err := f.view.Publish(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	used := usedBytes(t, f.view)
	if used < first+uint64(len(data))-4 {
		t.Fatalf("%d bytes after %d and a write of %d", used, first, len(data))
	}
	for less, want := range map[int64]error{0: nil, 1: fsapi.NoSpace} {
		g := newViewFixture(t)
		g.config.Limits.MaxSnapshotBytes = int64(used) - less
		var err error
		if g.view, err = logicalview.New(t.Context(), g.config); err != nil {
			t.Fatal(err)
		}
		if _, err := g.view.Stage(t.Context(), g.stage(t, 50, data)); !errors.Is(err, want) {
			t.Errorf("a limit of %d - %d: %v", used, less, err)
		}
	}

	// A slot without an effect changes no file.
	g := f.stage(t, 51, []byte("no"))
	digest, err := f.view.Stage(t.Context(), g)
	if err != nil {
		t.Fatal(err)
	}
	e = evidence(g, digest)
	e.NoEffect = true
	if err := f.view.Select(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	e.Acks = slices.Clone(f.config.Domains)
	if err := f.view.Publish(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	if n := usedBytes(t, f.view); n != used {
		t.Errorf("%d after a slot without an effect, not %d", n, used)
	}

	// A view that is restored knows it at once.
	config, _, _ := viewConfig(t)
	restored, err := logicalview.Restore(t.Context(), config, bytes.NewReader(recoveryBytes(t, f.view)), []byte("proof"))
	if err != nil {
		t.Fatal(err)
	}
	if n := usedBytes(t, restored); n != used {
		t.Errorf("restored: %d, not %d", n, used)
	}
}

// The answer does not wait for a publication that waits for a peer, and a closed view has none.
func TestUsedBytesDoNotWait(t *testing.T) {
	f := newViewFixture(t)
	before, asked := uint64(0), 0
	f.config.Verifier = verifierFunc(func(_ context.Context, c logicalview.Check) error {
		if c.Phase == logicalview.TransactionPublished { // under the view's lock
			asked++
			if n, known := f.view.UsedBytes(); !known || n != before {
				return errors.New("not the bytes before")
			}
		}
		return nil
	})
	var err error
	if f.view, err = logicalview.New(t.Context(), f.config); err != nil {
		t.Fatal(err)
	}
	before = usedBytes(t, f.view)
	r := prepared(t, f, 70)
	r.Gate()
	if err := r.Publish(t.Context(), txnPublication(f, 1)); err != nil {
		t.Fatal(err)
	}
	if err := r.Release(); err != nil || asked != 1 {
		t.Fatal(asked, err)
	}
	if n := usedBytes(t, f.view); n <= before {
		t.Errorf("%d after a transaction, %d before", n, before)
	}
	if err := f.view.Close(); err != nil {
		t.Fatal(err)
	}
	if n, known := f.view.UsedBytes(); known {
		t.Errorf("a closed view has %d", n)
	}
}
