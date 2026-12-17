package apply

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/vfs"
)

// TestSuspendRefusesReplacedImageOfPublishedCut (m55, review mutant M3b):
// a completed suspend published the image of the cut and APPLIED; the image
// is then replaced by other bytes. A second suspend of the same cut finds
// APPLIED in place, but it must still refuse the foreign image (Stale, "a
// different image") instead of reusing it.
func TestSuspendRefusesReplacedImageOfPublishedCut(t *testing.T) {
	f := newFixture(t, "sim")
	f.create("a", oid(20))
	f.write(oid(20), 0, []byte("payload"))
	progress := fresh(t, "sim", vfs.Config{})
	result, err := f.replay(fresh(t, "sim", vfs.Config{}), fresh(t, "sim", vfs.Config{}), progress, f.config)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = result.SuspendRestart(t.Context(), f.reader(), 1<<20); err != nil {
		t.Fatal(err)
	}
	name := imageName(f.config.Workspace, uint64(len(f.selection.Effects)-1))
	if err = progress.Unlink(t.Context(), name); err != nil {
		t.Fatal(err)
	}
	if err = writeFile(t.Context(), progress, name, []byte(`{"not":"this cut"}`)); err != nil {
		t.Fatal(err)
	}
	_, err = result.SuspendRestart(t.Context(), f.reader(), 1<<20)
	if !errors.Is(err, fsapi.Stale) || !strings.Contains(err.Error(), "a different image") {
		t.Fatalf("suspend over a replaced image of a published cut: %v", err)
	}
}

// TestSuspendSyncsEffectsBeforeEffectsDurable (m55, review mutant M4):
// applying effects syncs nothing since S4a, so the suspend's Store.Export
// barrier makes the cut's payloads and names durable before EffectsDurable.
// (Capture exports again later, so only this boundary tells the two apart.)
// A crash of the data root at that boundary, keeping only synced state,
// must keep every written payload byte.
func TestSuspendSyncsEffectsBeforeEffectsDurable(t *testing.T) {
	f := newFixture(t, "sim")
	f.create("a", oid(20))
	want := make([]byte, 8)
	for i := range want {
		want[i] = byte(i + 1)
		f.write(oid(20), i, want[i:i+1])
	}
	lose := vfs.Config{DataLoss: vfs.Lose, NamespaceLoss: vfs.Lose}
	data := fresh(t, "sim", lose)
	config := f.config
	stop := errors.New("crash at EffectsDurable")
	var got []byte
	config.Hook = func(ctx context.Context, b Boundary) error {
		if b != EffectsDurable {
			return nil
		}
		data.(*vfs.Simulator).Crash()
		a := oid(20).Allocation.String()
		file, err := data.Open(ctx, "objects/"+a[:2]+"/"+a+"/payload", os.O_RDONLY, 0)
		if err != nil {
			t.Fatalf("payload after a crash at EffectsDurable: %v", err)
		}
		defer func() { _ = file.Close() }()
		got = make([]byte, 64)
		n, _ := file.ReadAt(ctx, got, 0)
		got = got[:n]
		return stop
	}
	result, err := f.replay(data, fresh(t, "sim", lose), fresh(t, "sim", lose), config)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = result.SuspendRestart(t.Context(), f.reader(), 1<<20); !errors.Is(err, stop) {
		t.Fatalf("suspend did not reach EffectsDurable: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("payload after a crash at EffectsDurable: %q, want %q", got, want)
	}
}

// TestSuspendsShareOneProgressBudget (m55, review mutant M6): each published
// image counts against MaxProgressBytes once, so two suspends of different
// cuts whose images together exceed the budget publish only the first; the
// second is refused with NoSpace and publishes nothing.
func TestSuspendsShareOneProgressBudget(t *testing.T) {
	sizes := func(budget int64) ([]int64, error) {
		f := newFixture(t, "sim")
		f.create("a", oid(20))
		f.write(oid(20), 0, []byte("payload"))
		config := f.config
		config.MaxProgressBytes = budget
		progress := fresh(t, "sim", vfs.Config{})
		result, err := f.replay(fresh(t, "sim", vfs.Config{}), fresh(t, "sim", vfs.Config{}), progress, config)
		if err != nil {
			t.Fatal(err)
		}
		var got []int64
		for cut := range 2 {
			if cut > 0 {
				f.write(oid(20), 0, []byte("later"))
				if err = result.Advance(t.Context(), f.reader(), f.selection); err != nil {
					t.Fatal(err)
				}
			}
			before := progressFiles(t, progress)
			if _, err = result.SuspendRestart(t.Context(), f.reader(), 1<<20); err != nil {
				if after := progressFiles(t, progress); strings.Join(after, ",") != strings.Join(before, ",") {
					t.Fatalf("refused suspend changed the progress root: %v -> %v", before, after)
				}
				return got, err
			}
			name := imageName(config.Workspace, uint64(len(f.selection.Effects)-1))
			raw, err := readFile(t.Context(), progress, name, config.Storage.OwnerUID, 1<<20)
			if err != nil {
				t.Fatal(err)
			}
			got = append(got, int64(len(raw))+progressSize)
		}
		return got, nil
	}
	both, err := sizes(1 << 30)
	if err != nil || len(both) != 2 {
		t.Fatalf("suspends under a large budget: %v %v", both, err)
	}
	got, err := sizes(both[0] + both[1] - 1)
	if !errors.Is(err, fsapi.NoSpace) || len(got) != 1 {
		t.Fatalf("two suspends over a budget for %d+%d bytes: published %d, %v", both[0], both[1], len(got), err)
	}
	if got, err = sizes(both[0] + both[1]); err != nil || len(got) != 2 {
		t.Fatalf("two suspends within a budget of exactly %d+%d bytes: %d, %v", both[0], both[1], len(got), err)
	}
}
