package nfsdev

import (
	"context"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/nfsbudget"
	"git.buetow.org/homelabfs/internal/storage"
	"git.buetow.org/homelabfs/internal/vfs"
)

type seenFS struct {
	storage.Filesystem
	opened *[]string
}

func (s seenFS) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	*s.opened = append(*s.opened, name)
	return s.Filesystem.Open(ctx, name, flag, perm)
}

// TestOpenGateSource: the gate's probe stands between the writer and the files of the
// journal, and only there. Without one nothing is wrapped.
func TestOpenGateSource(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "volume")
	if err := Init(t.Context(), dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var opened []string
	probe := func(s storage.Filesystem) storage.Filesystem { return seenFS{s, &opened} }
	for _, o := range []GateOptions{{}, {Source: probe}} {
		v, err := OpenGate(t.Context(), dir, nfsbudget.Default(), o)
		if err != nil {
			t.Fatal(err)
		}
		if err := v.Close(); err != nil {
			t.Fatal(err)
		}
		if (len(opened) > 0) != (o.Source != nil) {
			t.Errorf("with a probe %v: %v", o.Source != nil, opened)
		}
	}
	if all := strings.Join(opened, "\n"); !strings.Contains(all, ".hfj") || strings.Contains(all, "payload") {
		t.Errorf("the probe saw %v", opened)
	}
}
