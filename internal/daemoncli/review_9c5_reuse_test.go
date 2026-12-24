package daemoncli

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/keptstore"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of 9c5-reuse (36f22464): the repair of a trimmed volume and its kept store.

func keptIndex(t *testing.T, c Config) string {
	t.Helper()
	workspaces := filepath.Join(c.VolumeDir, "workspaces")
	name, err := keptstore.Read(workspaces)
	if err != nil || name == "" {
		t.Fatalf("pointer %q: %v", name, err)
	}
	return filepath.Join(workspaces, name, "data", "index.db")
}

func requireRefusedBy(t *testing.T, err error, condition int) {
	t.Helper()
	var r *fsservice.TailRefused
	if !errors.As(err, &r) || r.Condition != condition {
		t.Fatalf("got %v, want C%d", err, condition)
	}
}

// TestReviewEmptyIndexStaysEmpty: a kept store whose index.db has 0 bytes (a crash
// right after the file was made, or damage) is refused. The refusal must leave the
// file as it was. bbolt opened read-write initialises a 0-byte file: it writes
// four pages and syncs. index.OpenBolt opens read-write, also for the repair.
// FAILS at 36f22464 (finding R1 of the review): the command writes 16384 bytes
// and then says "Nothing was changed". Opening read-only makes it pass.
func TestReviewEmptyIndexStaysEmpty(t *testing.T) {
	c, config := tornTrimmed(t)
	index := keptIndex(t, c)
	if err := os.Truncate(index, 0); err != nil {
		t.Fatal(err)
	}
	store := storeBytes(t, c)
	_, err := repairTailCLI(t, config, "")
	requireRefusedBy(t, err, 7)
	info, serr := os.Stat(index)
	if serr != nil {
		t.Fatal(serr)
	}
	if info.Size() != 0 {
		t.Errorf("the dry run wrote %d bytes into the kept store's index.db (it had 0): %v", info.Size(), err)
	}
	requireSameStore(t, c, store)
}

// TestReviewDamagedMetaPage: the newer of bbolt's two meta pages is damaged, so
// bbolt falls back to the older one, a checkpoint behind. The command must change
// nothing in the store, and whatever it decides, a start with Reuse and Trim must
// then serve every acknowledged file, or refuse.
func TestReviewDamagedMetaPage(t *testing.T) {
	c, config := tornTrimmed(t)
	index := keptIndex(t, c)
	raw, err := os.ReadFile(index)
	if err != nil {
		t.Fatal(err)
	}
	page := int(binary.LittleEndian.Uint32(raw[16+8:])) // meta: magic, version, page size
	txid := func(at int) uint64 { return binary.LittleEndian.Uint64(raw[at+64:]) }
	newer := 0
	if txid(page) > txid(0) {
		newer = page
	}
	raw[newer+72] ^= 0xff // its checksum
	if err = os.WriteFile(index, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	store := storeBytes(t, c)
	plan, err := repairTailCLI(t, config, "")
	requireSameStore(t, c, store)
	if err != nil {
		t.Logf("refused: %v", err)
		return
	}
	if _, err = repairTailCLI(t, config, planDigest(t, plan)); err != nil {
		t.Fatalf("cut: %v", err)
	}
	requireSameStore(t, c, store)
	l, err := openTrimmed(t.Context(), c)
	if err != nil {
		t.Logf("the start refuses after the cut: %v", err)
		return
	}
	checkTailFiles(t, l, trimmedFiles)
	if err = l.close(); err != nil {
		t.Fatal(err)
	}
}

// keptFloors is what the kept checkpoint says about the beginning of the journal.
func keptFloors(t *testing.T, c Config) (floor, next uint64) {
	t.Helper()
	// Closed before the return: the command takes the same lock.
	closing := func(c io.Closer) {
		if err := c.Close(); err != nil {
			t.Error(err)
		}
	}
	lock, v, err := lockForRepair(c)
	if err != nil {
		t.Fatal(err)
	}
	defer closing(lock)
	fc, err := repairConfig(c, v)
	if err != nil {
		t.Fatal(err)
	}
	kept, data, err := keptStore(t.Context(), c)
	if err != nil || kept == nil {
		t.Fatalf("kept store %v: %v", kept, err)
	}
	defer closing(data)
	source, err := vfs.NewOS(t.Context(), sourcePath(c))
	if err != nil {
		t.Fatal(err)
	}
	defer closing(source)
	fc.Source = source
	plan, err := fsservice.PlanTailRepair(t.Context(), fc, kept)
	if err != nil {
		t.Fatal(err)
	}
	return plan.Record.Floor, plan.Record.NextFloor
}

// TestReviewTrimmedFurther takes the closed segments away one by one, oldest first.
// As long as the journal begins at or before the floor, or right after the floor or
// the next floor, that is a state a trim leaves: the same plan. Any other beginning
// means that frames above the floor are missing: refused (C3) before anything is read
// further, and nothing changes. The kill can come before or after the trim removed
// the segment that ends at the floor, so the test asks the checkpoint where it is
// and does not take the first segment for that one. On a quiet machine that kill leaves
// a journal in which every beginning is right (32 of 32 with -race, 2026-12-24). So a
// second volume is killed when a full segment is behind the checkpoint: taking the one
// before it away as well is always a wrong beginning.
func TestReviewTrimmedFurther(t *testing.T) {
	journalBeginnings(t, tailChild{Files: trimmedFiles})
	if journalBeginnings(t, tailChild{Files: trimmedFiles, Behind: true}) == 0 {
		t.Fatal("no wrong beginning to try")
	}
}

// journalBeginnings tries every beginning of one volume's journal and returns how many
// of them were wrong, and so refused.
func journalBeginnings(t *testing.T, do tailChild) (refused int) {
	t.Helper()
	c, config := tornTrimmedBy(t, do)
	segments, err := filepath.Glob(filepath.Join(c.VolumeDir, "source", "segments", "*", "*", "*", "*", "owner", "*.hfj"))
	if err != nil || len(segments) < 2 {
		t.Fatalf("%v, %v", segments, err)
	}
	sort.Strings(segments)
	before, err := repairTailCLI(t, config, "")
	if err != nil {
		t.Fatal(err)
	}
	floor, next := keptFloors(t, c)
	store, away := storeBytes(t, c), t.TempDir()
	for i, name := range segments[:len(segments)-1] { // the last one is torn
		if err = os.Rename(name, filepath.Join(away, filepath.Base(name))); err != nil {
			t.Fatal(err)
		}
		var first uint64
		if _, err = fmt.Sscanf(filepath.Base(segments[i+1]), "%020d-", &first); err != nil {
			t.Fatal(err)
		}
		if first <= floor+1 || first == next+1 {
			same, err := repairTailCLI(t, config, "")
			if err != nil || planDigest(t, same) != planDigest(t, before) {
				t.Fatalf("journal from %d, floor %d, next floor %d: %v", first, floor, next, err)
			}
			continue
		}
		refused++
		for _, confirm := range []string{"", planDigest(t, before)} {
			_, err = repairTailCLI(t, config, confirm)
			requireRefusedBy(t, err, 3)
		}
	}
	requireSameStore(t, c, store)
	return refused
}
