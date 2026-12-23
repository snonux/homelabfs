package storage

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of 9c5-reuse, second look (74f157fc). Pre-existing, outside the diff:
// KeptRecord, which a start with Reuse calls (startAnchor), opens index.db
// read-write with Existing. A file of 0 bytes is then filled by bbolt (four pages,
// synced), although Durability part 3 says that index.db stays byte for byte on a
// refusal. This test logs what happens; it asserts only what the code does now.
func TestReviewStartFillsEmptyIndex(t *testing.T) {
	dir := t.TempDir()
	index := filepath.Join(dir, indexFile)
	if err := os.WriteFile(index, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	data, err := vfs.NewOS(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = data.Close() }()
	_, found, err := KeptRecord(context.Background(), data)
	info, serr := os.Stat(index)
	if serr != nil {
		t.Fatal(serr)
	}
	t.Logf("KeptRecord on a 0-byte index.db: found %v, err %v; index.db now %d bytes", found, err, info.Size())
	if info.Size() == 0 {
		t.Fatal("the start no longer fills an empty index.db: update the review")
	}
	if _, _, err = ReadKeptEvidence(context.Background(), data, Config{}); err == nil {
		t.Fatal("the repair's reader takes the filled file")
	}
}
