package storage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of 9c5-reuse, second look (74f157fc), P1; turned round by task rc5.
// KeptRecord, which a start with Reuse calls (startAnchor), and Reopen open index.db
// read-write, and bbolt fills a file of 0 bytes (four pages, synced). Durability part
// 3 says that index.db stays byte for byte on a refusal, so both refuse that file
// before bbolt opens it.
func TestReviewStartKeepsEmptyIndex(t *testing.T) {
	f := reuseOSFixture(t)
	f.store.Note(journalMark(f, 1, 0))
	if err := f.store.Close(); err != nil {
		t.Fatal(err)
	}
	if _, found, err := KeptRecord(t.Context(), f.data); err != nil || !found {
		t.Fatalf("the whole index: found %v, %v", found, err)
	}
	index := filepath.Join(f.dataDir, indexFile)
	if err := os.Truncate(index, 0); err != nil {
		t.Fatal(err)
	}
	requireEmpty := func(who string) {
		t.Helper()
		if info, err := os.Stat(index); err != nil || info.Size() != 0 {
			t.Fatalf("%s filled an empty index.db: %d bytes, %v", who, info.Size(), err)
		}
	}
	if _, found, err := KeptRecord(t.Context(), f.data); err != nil || found {
		t.Fatalf("an empty index: found %v, %v", found, err)
	}
	requireEmpty("KeptRecord")
	if _, _, err := Reopen(t.Context(), f.data, f.journal, f.config, f.position()); !errors.Is(err, ErrReuseRefused) {
		t.Fatalf("reopen over an empty index: %v", err)
	}
	requireEmpty("Reopen")
	if _, _, err := ReadKeptEvidence(t.Context(), f.data, f.config); err == nil {
		t.Fatal("the repair's reader takes the empty file")
	}
}

// TestReviewStartKeepsLoneEmptyIndex is the review's own case: nothing but the file.
func TestReviewStartKeepsLoneEmptyIndex(t *testing.T) {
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
	if serr != nil || err != nil || found || info.Size() != 0 {
		t.Fatalf("found %v, %v; index.db now %d bytes, %v", found, err, info.Size(), serr)
	}
	if _, _, err = ReadKeptEvidence(context.Background(), data, Config{}); err == nil {
		t.Fatal("the repair's reader takes the empty file")
	}
}
