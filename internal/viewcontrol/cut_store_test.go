package viewcontrol

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsservice"
	bolt "go.etcd.io/bbolt"
)

// Retained cut store (task c45, cut_store.go). These tests pin the
// durability conditions of docs/lab/C45-retained-cut-store.md: a cut and the
// ledger value that names it commit together, a cut is deleted only with
// its last reference, a pre-c45 ledger is refused, LedgerBytes still counts
// the cuts, and the restart digest covers them.

// ledgerFile is the rig controller's ledger file (the bbolt handle forgets
// its path once closed).
func (r *rig) ledgerFile() string { return filepath.Join(r.cc.Directory, "viewcontrol-v1.db") }

// closedDiskCuts is diskCuts of the rig's ledger file while no controller
// holds it open.
func (r *rig) closedDiskCuts() (map[string][]byte, []byte) {
	r.t.Helper()
	db, err := bolt.Open(r.ledgerFile(), 0600, nil)
	must(r.t, err)
	defer func() { must(r.t, db.Close()) }()
	return diskCuts(r.t, db)
}

// diskCuts reads the committed cut bucket and ledger value of db.
func diskCuts(t *testing.T, db *bolt.DB) (map[string][]byte, []byte) {
	t.Helper()
	cuts := map[string][]byte{}
	var value []byte
	must(t, db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(version))
		value = bytes.Clone(b.Get([]byte("state")))
		if b.Bucket(cutBucket) == nil {
			return errors.New("no cut bucket")
		}
		return b.Bucket(cutBucket).ForEach(func(k, v []byte) error { cuts[string(k)] = bytes.Clone(v); return nil })
	}))
	return cuts, value
}

// cutsConsistent reports why the committed cuts and ledger value of db
// disagree, or "": the value names exactly the stored cuts, each stored cut
// matches its key and ref, and the value carries no cut State.
func cutsConsistent(t *testing.T, db *bolt.DB) string {
	t.Helper()
	cuts, value := diskCuts(t, db)
	var saved struct{ Cuts map[string]cutRef }
	if err := json.Unmarshal(value, &saved); err != nil || saved.Cuts == nil {
		return "ledger value has no Cuts"
	}
	if bytes.Contains(value, []byte(`"State"`)) || bytes.Contains(value, []byte(`"Sources"`)) {
		return "ledger value carries cut contents"
	}
	if !slices.Equal(slices.Sorted(maps.Keys(cuts)), slices.Sorted(maps.Keys(saved.Cuts))) {
		return "stored cuts and references differ"
	}
	for key, raw := range cuts {
		var source fsservice.ControlledViewSource
		if json.Unmarshal(raw, &source) != nil || sourceKey(source) != key || refOf(source) != saved.Cuts[key] {
			return "stored cut does not match its key and reference: " + key
		}
	}
	return ""
}

// requireCutsConsistent fails unless db's cuts and ledger value agree.
func requireCutsConsistent(t *testing.T, db *bolt.DB) {
	t.Helper()
	if why := cutsConsistent(t, db); why != "" {
		t.Fatal(why)
	}
}

// TestCutStoreEverySaveCommitsCutsWithTheirReferences runs real mutations
// (each retains a new cut and prunes the old one) and checks, right after
// every committed save ("state-protected"), that the value names exactly
// the stored cuts. A save that changes no cut stages none ("cuts-staged")
// and so rewrites no cut.
func TestCutStoreEverySaveCommitsCutsWithTheirReferences(t *testing.T) {
	r := newZQ3Rig(t, 0)
	m := newMutator(r, 0)
	saves, staged := 0, 0
	var problem string
	r.controller.config.Failpoint = func(name string) error {
		switch name {
		case "cuts-staged":
			staged++
		case "state-protected":
			saves++
			if why := cutsConsistent(t, r.controller.db); why != "" && problem == "" {
				problem = why
			}
		}
		return nil
	}
	m.run(12)
	if problem != "" {
		t.Fatal(problem)
	}
	if staged == 0 || saves < 12 {
		t.Fatalf("%d saves staged cut changes %d times", saves, staged)
	}
	r.controller.mu.Lock()
	defer r.controller.mu.Unlock()
	staged = 0
	must(t, r.controller.save())
	if staged != 0 {
		t.Fatal("a save without a cut change staged cuts")
	}
	cuts, _ := diskCuts(t, r.controller.db)
	if len(cuts) != len(r.controller.stored) || len(cuts) != len(r.controller.state.Sources) {
		t.Fatalf("%d stored cuts, %d recorded, %d retained", len(cuts), len(r.controller.stored), len(r.controller.state.Sources))
	}
}

// cutChange retains the current cut and prunes every other unpinned cut in
// memory, as an admission does before its save; it returns the cut's key.
// c.mu is held.
func cutChange(r *rig) string {
	r.t.Helper()
	c := r.controller
	source, err := c.capture(r.t.Context())
	must(r.t, err)
	must(r.t, c.remember(source))
	key := sourceKey(source)
	c.pruneSources(key)
	return key
}

// crashSave runs one save that changes the cuts with failpoint point
// returning errCrash, and returns the retained cut's key and the keys and
// value on disk before the save.
func crashSave(r *rig, point string) (string, []string, []byte) {
	r.t.Helper()
	newMutator(r, 0).run(2)
	c := r.controller
	before, value := diskCuts(r.t, c.db)
	c.config.Failpoint = func(name string) error {
		if name == point {
			return errCrash
		}
		return nil
	}
	c.mu.Lock()
	key := cutChange(r)
	if _, stored := before[key]; stored {
		r.t.Fatal("the current cut was stored already; the save changes no cut")
	}
	err := c.save()
	c.mu.Unlock()
	if !errors.Is(err, errCrash) || !c.poisoned.Load() {
		r.t.Fatalf("crash at %s: %v, poisoned %v", point, err, c.poisoned.Load())
	}
	return key, slices.Sorted(maps.Keys(before)), value
}

// TestCutStoreCrashBeforeLedgerValue crashes inside the save transaction
// after the cut writes and deletes ("cuts-staged") and before the ledger
// value: bbolt rolls the whole transaction back, so the disk keeps the old
// value and exactly the old cuts, and the reopened controller loads them.
func TestCutStoreCrashBeforeLedgerValue(t *testing.T) {
	r := newZQ3Rig(t, 0)
	key, before, value := crashSave(r, "cuts-staged")
	cuts, after := diskCuts(t, r.controller.db)
	if !bytes.Equal(after, value) || !slices.Equal(slices.Sorted(maps.Keys(cuts)), before) {
		t.Fatal("a rolled-back save changed the protected value or cuts")
	}
	if _, ok := cuts[key]; ok {
		t.Fatal("the rolled-back cut is stored")
	}
	r.crashReopen(after, nil)
	requireCutsConsistent(t, r.controller.db)
	for _, k := range before {
		if _, ok := r.controller.state.Sources[k]; !ok {
			t.Fatal("reopen lost a protected cut")
		}
	}
}

// TestCutStoreCrashAfterCommit crashes right after the save committed
// ("state-protected"), before its reply: the new cut and its reference are
// both durable, the pruned cuts and their references both gone.
func TestCutStoreCrashAfterCommit(t *testing.T) {
	r := newZQ3Rig(t, 0)
	key, before, _ := crashSave(r, "state-protected")
	cuts, value := diskCuts(t, r.controller.db)
	if _, ok := cuts[key]; !ok {
		t.Fatal("the committed cut is not stored")
	}
	requireCutsConsistent(t, r.controller.db)
	r.crashReopen(value, nil)
	requireCutsConsistent(t, r.controller.db)
	if _, ok := r.controller.state.Sources[key]; !ok {
		t.Fatal("reopen lost the committed cut")
	}
	for _, k := range before {
		if _, kept := cuts[k]; !kept {
			return // a pruned cut went with its reference
		}
	}
	t.Fatal("the save pruned no cut; the test needs one")
}

// TestCutStoreFileRollback restores the ledger file from before a cut-changing
// save, as a write that never reached the disk: the old value and old cuts
// reopen together.
func TestCutStoreFileRollback(t *testing.T) {
	r := newZQ3Rig(t, 0)
	newMutator(r, 0).run(2)
	c := r.controller
	old, err := os.ReadFile(c.db.Path())
	must(t, err)
	_, value := diskCuts(t, c.db)
	c.mu.Lock()
	cutChange(r)
	must(t, c.save())
	c.mu.Unlock()
	r.crashReopen(value, old)
	requireCutsConsistent(t, r.controller.db)
}

// TestCutStorePruneOnlyDeletesWithReference prunes without retaining a new
// cut: a crash before the value keeps both the cut and its reference, a
// commit removes both.
func TestCutStorePruneOnlyDeletesWithReference(t *testing.T) {
	r := newZQ3Rig(t, 0)
	newMutator(r, 0).run(2)
	c := r.controller
	c.mu.Lock()
	cutChange(r)
	must(t, c.save())
	current := slices.Collect(maps.Keys(c.state.Sources))
	c.pruneSources("") // nothing pins the current cut outside a recall
	pruned := len(c.state.Sources) == 0
	c.config.Failpoint = func(name string) error {
		if name == "cuts-staged" {
			return errCrash
		}
		return nil
	}
	err := c.save()
	c.mu.Unlock()
	if !pruned || !errors.Is(err, errCrash) {
		t.Fatalf("prune: pruned %v, save %v", pruned, err)
	}
	cuts, value := diskCuts(t, c.db)
	if len(cuts) != len(current) {
		t.Fatal("a rolled-back prune deleted a cut")
	}
	requireCutsConsistent(t, c.db)
	r.crashReopen(value, nil)
	requireCutsConsistent(t, r.controller.db)
}

// rewriteDisk closes the controller and edits its ledger file directly.
func (r *rig) rewriteDisk(edit func(b *bolt.Bucket) error) {
	r.t.Helper()
	must(r.t, r.controller.Close())
	db, err := bolt.Open(r.ledgerFile(), 0600, nil)
	must(r.t, err)
	must(r.t, db.Update(func(tx *bolt.Tx) error { return edit(tx.Bucket([]byte(version))) }))
	must(r.t, db.Close())
}

// reopenErr reopens the rig's ledger granting recovery for value.
func (r *rig) reopenErr(value []byte) error {
	r.t.Helper()
	r.facts.mu.Lock()
	r.facts.recovery = hash(value)
	r.facts.mu.Unlock()
	_, err := New(r.t.Context(), r.cc)
	return err
}

// firstCut returns one stored cut's key and decoded content.
func firstCut(t *testing.T, cuts map[string][]byte) (string, fsservice.ControlledViewSource) {
	t.Helper()
	key := slices.Sorted(maps.Keys(cuts))[0]
	var source fsservice.ControlledViewSource
	must(t, json.Unmarshal(cuts[key], &source))
	return key, source
}

// TestCutStoreRewritesCutWhoseReferenceChanged changes a retained cut's
// metadata in memory under the same key, which no controller path does: the
// next save writes the cut again, so the disk never pairs a reference with
// another cut's bytes.
func TestCutStoreRewritesCutWhoseReferenceChanged(t *testing.T) {
	r := newZQ3Rig(t, 0)
	c := r.controller
	c.mu.Lock()
	key := slices.Sorted(maps.Keys(c.state.Sources))[0]
	source := c.state.Sources[key]
	source.Applied.Sequence++
	c.state.Sources[key] = source
	must(t, c.save())
	c.mu.Unlock()
	requireCutsConsistent(t, c.db)
	cuts, _ := diskCuts(t, c.db)
	var stored fsservice.ControlledViewSource
	must(t, json.Unmarshal(cuts[key], &stored))
	if stored.Applied != source.Applied {
		t.Fatal("the changed cut was not written again")
	}
}
