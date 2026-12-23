package daemoncli

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/keptstore"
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

// TestReviewTrimmedFurther: the journal lost its first retained segment, so it
// begins after neither the floor nor the next floor of the kept checkpoint. That is
// refused before anything is read further (C3), and nothing changes.
func TestReviewTrimmedFurther(t *testing.T) {
	c, config := tornTrimmed(t)
	segments, err := filepath.Glob(filepath.Join(c.VolumeDir, "source", "segments", "*", "*", "*", "*", "owner", "*.hfj"))
	if err != nil || len(segments) < 2 {
		t.Fatalf("%v, %v", segments, err)
	}
	sort.Strings(segments)
	away := filepath.Join(t.TempDir(), "first.hfj")
	// The first retained segment ends at the checkpoint's floor here, so without it
	// the journal begins at floor+1, which is a state that a trim leaves: the same plan.
	before, err := repairTailCLI(t, config, "")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(segments[0], away); err != nil {
		t.Fatal(err)
	}
	same, err := repairTailCLI(t, config, "")
	if err != nil || planDigest(t, same) != planDigest(t, before) {
		t.Fatalf("without the segment that ends at the floor: %v", err)
	}
	// One more segment gone: frames above the floor are missing, so refuse.
	if err = os.Rename(segments[1], away+"2"); err != nil {
		t.Fatal(err)
	}
	store := storeBytes(t, c)
	for _, confirm := range []string{"", planDigest(t, before)} {
		_, err = repairTailCLI(t, config, confirm)
		requireRefusedBy(t, err, 3)
	}
	requireSameStore(t, c, store)
}
