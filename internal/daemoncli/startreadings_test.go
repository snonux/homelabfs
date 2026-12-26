package daemoncli

import (
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/workstats"
)

// startWork is what a start may do for each byte of the journal: how often it is read from the disk
// whole, and how many bytes are hashed and encoded.
type startWork struct {
	readings      int64
	hashed, coded float64
}

// TestStartReadings: a start takes time for each reading of the journal and for each hash over it, so a
// change that adds one must say so here (task 6m5). These are counts: they do not depend on the machine.
// The hashes have in them, beside those of the readings, the chain over the history, the identities of
// the operations and the payload blocks, once each.
func TestStartReadings(t *testing.T) {
	for _, tc := range []struct {
		name      string
		trim, key bool
		most      startWork
	}{
		{"nfs-serve with the key", false, true, startWork{11, 30.5, 17.5}},
		{"nfs-serve", false, false, startWork{9, 25.5, 14.5}},
		{"nfs-serve with trim", true, false, startWork{7, 18.2, 10.2}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := stoppedVolume(t, startWay{trim: tc.trim, key: tc.key, config: smallSegments(nfsDefault)})
			askRoom(t)
			size, before := journalSize(t, c), workstats.Read()
			l := openVolumeWith(t, c, smallSegments(nfsDefault))
			did := workstats.Read().Sub(before)
			closeTrimVolume(t, l)
			hashed, coded := float64(did.HashedBytes)/float64(size), float64(did.EncodedBytes)/float64(size)
			t.Logf("journal %d bytes, read %d (%.3f times), hashed %.3f times, encoded %.3f times", size, did.RecordBytesRead, float64(did.RecordBytesRead)/float64(size), hashed, coded)
			if did.RecordBytesRead != tc.most.readings*size {
				t.Errorf("read %d bytes of a journal of %d: want %d whole readings", did.RecordBytesRead, size, tc.most.readings)
			}
			if hashed > tc.most.hashed || coded > tc.most.coded {
				t.Errorf("for each byte of the journal %.2f were hashed and %.2f encoded, want at most %.2f and %.2f", hashed, coded, tc.most.hashed, tc.most.coded)
			}
		})
	}
}

func journalSize(t *testing.T, c Config) (size int64) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(filepath.Dir(firstSegment(t, c)), "*.hfj"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range files {
		info, err := os.Stat(name)
		if err != nil {
			t.Fatal(err)
		}
		size += info.Size()
	}
	return size
}
