package normalnode

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/recovery"
	"git.buetow.org/homelabfs/internal/vfs"
)

type intentParent struct {
	vfs.FS
	calls int
	fault error
}

func (d *intentParent) SyncDir(ctx context.Context, dir string) error {
	d.calls++
	if d.fault != nil {
		return d.fault
	}
	return d.FS.SyncDir(ctx, dir)
}

func TestRestartIntentKeepsFirstRecord(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	root, err := vfs.NewOS(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := root.Close(); err != nil {
			t.Error(err)
		}
	}()
	fault := errors.New("parent failed")
	d := &intentParent{FS: root, fault: fault}
	data := []byte("only this attempt")
	if err := saveIntent(ctx, d, "first", data); !errors.Is(err, fault) {
		t.Fatal(err)
	}
	d.fault = nil
	if err := saveIntent(ctx, d, "first", data); err != nil || d.calls != 2 {
		t.Fatalf("sync calls %d, err %v", d.calls, err)
	}
	for _, other := range []string{"only that attempt", "only", "only this attempt!"} {
		if err := saveIntent(ctx, d, "first", []byte(other)); err == nil {
			t.Fatalf("accepted %q", other)
		}
	}
	raw, err := os.ReadFile(filepath.Join(dir, "first"))
	if err != nil || string(raw) != string(data) {
		t.Fatalf("original intent %q, err %v", raw, err)
	}
	if err := os.Link(filepath.Join(dir, "first"), filepath.Join(dir, "second")); err != nil {
		t.Fatal(err)
	}
	if err := saveIntent(ctx, d, "first", data); err == nil {
		t.Fatal("linked record accepted")
	}
}

func TestRestartIntentLimits(t *testing.T) {
	r := restartIntent{attempt: id(11), closure: id(12)}
	for _, phase := range []recovery.Phase{recovery.Discovering, recovery.Reconciling, recovery.Installing, recovery.Serving} {
		if err := r.Intent(t.Context(), r.closure, phase); err == nil {
			t.Fatalf("recorded %s", phase)
		}
	}
	if err := r.Intent(t.Context(), id(13), recovery.Excluding); err == nil {
		t.Fatal("another closure")
	}
	n, a := restartNode(t, true)
	f := &fakeRestart{streams: restartStreams(a)}
	c := f.config()
	c.RecordExclusion, c.ListAfterExclusion, c.Store = true, true, nil
	if _, err := n.RunRestart(t.Context(), c); err == nil || len(f.asked) != 0 {
		t.Fatalf("unordered node asked for exclusion: %v %v", f.asked, err)
	}
}
