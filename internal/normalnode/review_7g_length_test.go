package normalnode

import (
	"errors"
	"os"
	"testing"

	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Each bit of the head and of the end of the file, damaged alone: the file is to blame, and nothing of it is kept.
func TestReview7gEachDamagedHeadIsOfTheFile(t *testing.T) {
	x, n := behindI4of7d(t, 10010, vfs.Lose, 90, keepstore.Limits{})
	if x == nil {
		t.Fatal("nothing selected")
	}
	x.closesOld()
	a := n[0]
	if _, err := a.v.ServeSuccessor(t.Context(), a.ask); err != nil {
		t.Fatal(err)
	}
	paths, err := a.SaveBase(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(paths[1])
	if err != nil {
		t.Fatal(err)
	}
	back, store := followsWithRuns(t, x.old, x.old.Sequencer.Node)
	path := back.takeover.successors.BasePath(a.ask.Hash)
	blamed := 0
	for at := range len(raw) {
		if at > 80 && at < len(raw)-48 {
			continue
		}
		for bit := range 8 {
			bad := append([]byte(nil), raw...)
			bad[at] ^= 1 << bit
			writeRaw(t, path, string(bad), 0o600)
			err := back.takesBase(t.Context(), a.ask.Authority, a.ask.Hash)
			if _, ok, lerr := store.Load(t.Context(), a.ask.Hash); err == nil || ok || lerr != nil {
				t.Fatalf("byte %d: %v %v %v", at, err, ok, lerr)
			}
			if !errors.Is(err, ErrBaseFile) {
				if blamed++; blamed == 1 {
					t.Logf("byte %d bit %d: %v", at, bit, err)
				}
			}
		}
	}
	if blamed > 0 {
		t.Errorf("%d damaged files are said to be a fault of the store", blamed)
	}
}
