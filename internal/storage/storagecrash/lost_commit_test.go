package storagecrash

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/storage"
)

// Cures of the review of rc5 (B1, N1): what a start accepts after the commit that
// allowed a trim was lost, and above all what it still refuses. lostCommit makes
// the volume; its journal starts right after next_floor.

func journalPath(v volume, name string) string {
	return filepath.Join(v.Base, "source", baseConfig().Stream.Directory(), name)
}

func firstOf(t *testing.T, name string) (first uint64) {
	t.Helper()
	if _, err := fmt.Sscanf(name, "%020d-", &first); err != nil {
		t.Fatal(name, err)
	}
	return first
}

// requireRefused starts v with both keys. No start may serve or change the journal,
// or build another workspace.
func requireRefused(t *testing.T, v volume, why string) {
	t.Helper()
	files, workspace := journalFiles(t, v), latestWorkspace(v.Base)
	for _, v.Trim = range []bool{true, false} {
		n, err := reopenReuse(t, v, false)
		if err == nil {
			n.close()
			t.Fatalf("%s, trim=%v: it started", why, v.Trim)
		}
		if !strings.Contains(err.Error(), "stale index") && !strings.Contains(err.Error(), "journal stream corruption") {
			t.Fatalf("%s, trim=%v: %v", why, v.Trim, err)
		}
		if now := journalFiles(t, v); !slices.Equal(now, files) || latestWorkspace(v.Base) != workspace {
			t.Fatalf("%s, trim=%v: the refused start changed %v to %v", why, v.Trim, files, now)
		}
	}
}

// TestKeptNextFloorStaysTrue is the other direction of B1. A next_floor that many
// records carried with the key off still accepts exactly one beginning: the one
// whose missing part is in the store. Every later one lacks frames and is refused,
// also when the key was on again and trimmed past it.
func TestKeptNextFloorStaysTrue(t *testing.T) {
	for _, first := range []bool{false, true} {
		t.Run(fmt.Sprintf("first trim %v", first), func(t *testing.T) {
			v, want := lostCommit(t, first)
			begin := firstOf(t, journalFiles(t, v)[0])
			v.Trim = false
			for round := range 3 {
				n, err := reopenReuse(t, v, false)
				if err != nil {
					t.Fatal(err)
				}
				epoch := n.service.Status().Catalog.Epoch
				runRound(t, n, round, uint64(40+round), 250, want, nil)
				rec := n.service.Status().Catalog
				if next := storage.MarkSequence(rec.NextFloor); next != begin-1 || rec.Epoch < epoch+5 {
					t.Fatalf("round %d: next_floor %d, want %d; epoch %d after %d", round, next, begin-1, rec.Epoch, epoch)
				}
				if err = n.stop(); err != nil {
					t.Fatal(err)
				}
				n.close()
			}
			files := journalFiles(t, v)
			if len(files) < 3 {
				t.Fatalf("fixture: %v", files)
			}
			for _, on := range []bool{true, false} {
				startsAndServes(t, copyVolume(t, v), on, want, "the beginning after next_floor")
			}
			for gone := 1; gone < len(files); gone++ {
				c := copyVolume(t, v)
				for _, name := range files[:gone] {
					if err := os.Remove(journalPath(c, name)); err != nil {
						t.Fatal(err)
					}
				}
				requireRefused(t, c, fmt.Sprintf("the journal begins at %s", files[gone]))
			}
			requireStaleAfterTrim(t, v, want, begin)
		})
	}
}

// requireStaleAfterTrim trims v past its kept next_floor and then puts back the
// index that still carries it.
func requireStaleAfterTrim(t *testing.T, v volume, want map[string][]byte, begin uint64) {
	t.Helper()
	indexDB := filepath.Join(workspaceDir(v.Base, latestWorkspace(v.Base)), "data", "index.db")
	old, err := os.ReadFile(indexDB)
	if err != nil {
		t.Fatal(err)
	}
	v.Trim = true
	n, err := reopenReuse(t, v, false)
	if err != nil {
		t.Fatal(err)
	}
	runRound(t, n, 9, 49, 200, want, nil)
	if err = n.stop(); err != nil {
		t.Fatal(err)
	}
	n.close()
	if now := firstOf(t, journalFiles(t, v)[0]); now <= begin {
		t.Fatalf("fixture: with the key on again the journal still begins at %d", now)
	}
	startsAndServes(t, v, true, want, "the key on again")
	if err = os.WriteFile(indexDB, old, 0o600); err != nil {
		t.Fatal(err)
	}
	requireRefused(t, v, "an old index with the kept next_floor")
}

// TestLostCommitInterruptedTrim (N1): the commit is lost and its trim was
// interrupted, so a segment below next_floor is still there. The first trim, which
// drops many, starts. A later one is refused as before rc5, fail closed (see also
// TestReviewTrimmedFurther). A segment that reaches over next_floor is none that a
// trim leaves.
func TestLostCommitInterruptedTrim(t *testing.T) {
	for _, first := range []bool{false, true} {
		t.Run(fmt.Sprintf("first trim %v", first), func(t *testing.T) {
			v, want := lostCommit(t, first)
			begin := firstOf(t, journalFiles(t, v)[0])
			plant := func(last uint64) volume {
				c := copyVolume(t, v)
				// Only the name of a leftover counts: no start reads below the anchor.
				if err := os.WriteFile(journalPath(c, fmt.Sprintf("%020d-%020d.hfj", begin-3, last)), []byte("leftover"), 0o600); err != nil {
					t.Fatal(err)
				}
				return c
			}
			if !first {
				requireRefused(t, plant(begin-1), "a later trim was interrupted")
				return
			}
			for _, on := range []bool{true, false} {
				c := plant(begin - 1)
				startsAndServes(t, c, on, want, "the first start")
				startsAndServes(t, c, !on, want, "the second start")
			}
			requireRefused(t, plant(begin+1), "a segment reaches over next_floor")
		})
	}
}

// TestFirstTrimLostCommitHalfFrame (N1): the repair takes the same beginning as the
// start, and its plan says that the store holds the only copy, although the
// record has no floor.
func TestFirstTrimLostCommitHalfFrame(t *testing.T) {
	v, want := lostCommit(t, true)
	last := lastFrame(t, v)
	next := bytes.Clone(last.data)
	binary.BigEndian.PutUint64(next[88:], last.seq+1)
	addTail(t, v, next[:len(next)/2])
	startTorn(t, v, nil)
	plan, err := repairer{v: v}.plan(t)
	if err != nil {
		t.Fatal(err)
	}
	if r := plan.Record; r == nil || r.Floor != 0 || r.NextFloor == 0 || r.Anchor != r.NextFloor {
		t.Fatalf("record of the plan %+v", r)
	}
	if err = (repairer{v: v}).repair(t, plan.Digest); err != nil {
		t.Fatal(err)
	}
	requireServes(t, v, nil, want)
}
