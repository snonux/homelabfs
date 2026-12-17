package segment

import (
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
	"git.buetow.org/homelabfs/internal/workstats"
)

// TestReadBackCountsRecoverAndReader pins both read-back hooks (task i55):
// opening a reader runs Recover over every frame, then the reader returns
// each frame again, so a full read counts every frame twice.
func TestReadBackCountsRecoverAndReader(t *testing.T) {
	s := testStream(1)
	sim := simulator(t, vfs.Config{}, s)
	w := mustWriter(t, sim, s, testOptions(s))
	for range 25 { // several segments at MaximumBytes 1200
		mustAppend(t, w, s)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	before := workstats.Read()
	entries := readAll(t, sim, s)
	got := workstats.Read().Sub(before)
	var size int64
	for _, e := range entries {
		size += int64(len(e.Bytes))
	}
	if got.RecordsRead != 2*int64(len(entries)) || got.RecordBytesRead != 2*size {
		t.Fatalf("read back %d records / %d bytes, want %d / %d (Recover and Reader)", got.RecordsRead, got.RecordBytesRead, 2*len(entries), 2*size)
	}
}
