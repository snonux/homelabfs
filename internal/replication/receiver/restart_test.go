package receiver

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/vfs"
)

func TestRestartCopiesTree(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	d, err := vfs.NewOS(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := d.Close(); err != nil {
			t.Error(err)
		}
	}()
	for i := range 65 {
		s := streamOf(origins[0])
		s.Journal = id(byte(i + 1))
		if err := os.MkdirAll(filepath.Join(root, replicaDirectory(s)), 0700); err != nil {
			t.Fatal(err)
		}
		if i == 63 {
			got, b, err := RestartCopies(ctx, d, authority(), selfNode)
			if err != nil || len(got) != 64 {
				t.Fatalf("64 copies: %d %v", len(got), err)
			}
			if err := b.Mkdir(ctx, "unexpected", 0700); err == nil {
				t.Fatal("writable copy backend")
			}
			if _, _, err := RestartCopies(ctx, d, authority(), origins[0]); err == nil {
				t.Fatal("own journal accepted as copy")
			}
		}
	}
	if got, b, err := RestartCopies(ctx, d, authority(), selfNode); !errors.Is(err, segment.ErrLimit) || got != nil || b != nil {
		t.Fatalf("65 copies: %d %v", len(got), err)
	}
}
