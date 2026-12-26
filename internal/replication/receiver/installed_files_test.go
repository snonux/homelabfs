package receiver

import (
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

func TestInstalledNeedsEveryNamedArchive(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	b, err := vfs.NewOS(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = b.Close() }()
	if err := os.Mkdir(filepath.Join(dir, "root"), 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name, data string) record.ArtifactRef {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "root", name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		return record.ArtifactRef{Name: name, Length: uint64(len(data)), SHA256: sha256.Sum256([]byte(data))}
	}
	m := record.ClosureCheckpoint{Baseline: write("image", "base"), Archive: []record.ArchiveRef{
		{Artifact: write("first", "abc")}, {Artifact: write("second", "def")},
	}}
	if err := verifyInstalledFiles(ctx, b, "root", m); err != nil {
		t.Fatal(err)
	}
	for _, data := range []string{"deg", "de", "defg"} {
		write("second", data)
		if err := verifyInstalledFiles(ctx, b, "root", m); !errors.Is(err, ErrStagingBlocked) {
			t.Fatalf("changed archive %q: %v", data, err)
		}
	}
}
