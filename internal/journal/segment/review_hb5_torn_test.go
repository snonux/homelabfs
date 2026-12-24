package segment

import (
	"bytes"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs/vfstest"
)

// Review of hb5-torn-earlier: a full disk, or any other failed call, at every step of the
// move. The daemon host does not crash, so nothing unsynced is lost, and what the failed
// call left behind stays. The same command again must come to the same end.
func TestReviewHb5MoveFailsAtEachStep(t *testing.T) {
	stream := originFixture().Stream
	rest := originFrame(t, 5)[:99]
	for part := range 3 {
		steps := 0
		for left := 0; ; left++ {
			sim := keepAll(t)
			ownDisk(t, sim, 4, originSealName(1), secondSeal(t))
			writeRaw(t, sim, OriginDirectory(stream)+"/"+originName(5), rest)
			c := &vfstest.Cut{Simulator: sim, Left: left, Part: part}
			end, err := FindOwnCutEnd(t.Context(), c, stream, rollLimit(2))
			if err != nil || end == nil {
				t.Fatalf("the look: %+v, %v", end, err)
			}
			err = setAside(t, c, end)
			if !c.Hit {
				if err != nil {
					t.Fatal(err)
				}
				break
			}
			steps++
			if err == nil {
				t.Fatalf("part %d, step %d failed, and the move says done", part, left)
			}
			again, err := FindOwnCutEnd(t.Context(), sim, stream, rollLimit(2))
			if err != nil {
				t.Fatalf("part %d, step %d: the next look: %v", part, left, err)
			}
			if again != nil {
				if !bytes.Equal(again.Bytes, rest) {
					t.Fatalf("part %d, step %d: other bytes", part, left)
				}
				if err := setAside(t, sim, again); err != nil {
					t.Fatalf("part %d, step %d: the second run: %v", part, left, err)
				}
			}
			assertFrameBytes(t, sim, end.Path, rest)
			assertFrameBytes(t, sim, TornEvidenceDirectory(stream)+"/note.json", []byte("why"))
			if s, err := OpenRollingOriginSource(t.Context(), sim, stream, rollLimit(2)); err != nil || s.Next() != 5 {
				t.Fatalf("part %d, step %d: the journal: %v", part, left, err)
			}
		}
		if steps < 8 {
			t.Fatalf("only %d steps", steps)
		}
	}
}

// Evidence with the same name and other bytes is never replaced.
func TestReviewHb5EvidenceIsNotReplaced(t *testing.T) {
	sim := keepAll(t)
	rest := originFrame(t, 4)[:100]
	stream := ownDisk(t, sim, 3, originName(4), rest)
	end, err := FindOwnCutEnd(t.Context(), sim, stream, rollLimit(2))
	if err != nil || end == nil {
		t.Fatal(end, err)
	}
	if err := mkdirPrivate(t.Context(), sim, TornEvidenceDirectory(stream), ErrTornRefused); err != nil {
		t.Fatal(err)
	}
	writeRaw(t, sim, end.Path, []byte("something else"))
	if err := setAside(t, sim, end); err == nil {
		t.Fatal("the move replaced other evidence")
	}
	assertFrameBytes(t, sim, end.Path, []byte("something else"))
	assertFrameBytes(t, sim, OriginDirectory(stream)+"/"+originName(4), rest)
}
