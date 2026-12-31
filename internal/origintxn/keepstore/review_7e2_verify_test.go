package keepstore

import (
	"bytes"
	"context"
	"path"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
)

// What an earlier look read counts only as long as its name leads to the same file, as with the baseline of a checkpoint
// (closurestore.Checks). A file that went, or that another one replaced, is one that L1 cannot read.
func TestReview7e2VerifyKnowsItsFile(t *testing.T) {
	for name, whole := range map[string]bool{"gone behind a whole check": true, "replaced behind the first part": false} {
		t.Run(name, func(t *testing.T) {
			disk, err := vfs.NewSimulator(vfs.Config{})
			if err != nil {
				t.Fatal(err)
			}
			slow := &slowly{Backend: disk}
			s := openTakeovers(t, slow, Limits{})
			want := taken(t, 3)
			for i := range byte(3) {
				want.Witnesses[0].Ledger = append(want.Witnesses[0].Ledger, bytes.Repeat([]byte{i + 1}, 1<<20))
			}
			if err := s.Keep(t.Context(), want); err != nil {
				t.Fatal(err)
			}
			hash, file := hashOf(t, want.Successor), path.Join(takeoverDir, s.names[0])
			var c Check
			ctx, end := context.WithCancel(t.Context())
			defer end()
			if !whole {
				slow.end = end
			}
			if _, _, err := s.Verify(ctx, hash, &c); (err == nil) != whole || c.at == 0 {
				t.Fatal(err, c.at)
			}
			slow.end = nil
			if whole {
				err = disk.Unlink(t.Context(), file)
			} else {
				raw, encodes := encodeTakeover(want)
				if encodes != nil {
					t.Fatal(encodes)
				}
				raw[100] ^= 1 // in the part that was read before
				err = vfs.PublishFile(t.Context(), disk, takeoverDir+"/"+temporary, file, raw, nil)
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := s.Load(t.Context(), hash); err == nil {
				t.Fatal("L1 can read it")
			}
			if _, _, err := s.Verify(t.Context(), hash, &c); err == nil {
				t.Error("L1 cannot read it, and the look says that it can")
			}
		})
	}
}
