package segment

import (
	"context"
	"crypto/sha256"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
)

// TestPinnedDigestIsOfTheWholeFile: the hash that a cursor pins for a segment is taken on from the
// content digest of its SEAL (task 6m5), and is that of every byte of the file, also when the cursor
// saw the segment grow and get its SEAL in more than one step.
func TestPinnedDigestIsOfTheWholeFile(t *testing.T) {
	s := testStream(1)
	sim := simulator(t, vfs.Config{}, s)
	w := mustWriter(t, sim, s, testOptions(s))
	c := NewCursor(sim, s, RecoveryOptions{})
	visit := func(Entry) error { return nil }
	if err := c.Refresh(context.Background(), func() {}, visit); err != nil {
		t.Fatal(err)
	}
	sealed := 0
	for range 25 {
		mustAppend(t, w, s)
		if err := c.Extend(context.Background(), visit); err != nil {
			t.Fatal(err)
		}
		sealed = 0
		for i := range c.VerifiedSegments() {
			v, ok := c.Verified(i)
			if raw := fileBytes(t, sim, v.Name); !ok || int64(len(raw)) != v.Size || sha256.Sum256(raw) != v.SHA256 {
				t.Fatalf("segment %d: %+v is not the hash of its %d bytes", i, v, len(raw))
			}
			if v.Sealed {
				sealed++
			}
		}
	}
	if sealed < 2 {
		t.Fatalf("%d segments with a SEAL", sealed)
	}
}
