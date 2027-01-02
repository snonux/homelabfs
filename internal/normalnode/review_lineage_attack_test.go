package normalnode

import (
	"maps"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// overTheirs is A under an authority that came of another one with the same cluster, closure, sequencer, journals and slot numbers, over
// the store that a real producer made there, up to slot 7 with every claim retired.
func overTheirs(t *testing.T, seed uint64, edit func(map[string]string)) (w *retireWorld, theirs publishedCheckpoint) {
	t.Helper()
	statedSettings.Delete(seed)
	old := newRetireWorld(t, seed, 1)
	old.fed(4)
	old.mustPass(old.p)
	old.fed(3)
	old.mustPass(old.p)
	old.keeps("theirs")
	if err := old.p.closeStore(); err != nil {
		t.Fatal(err)
	}
	theirs = old.newest()
	files := diskFiles(t, old.disk)
	if edit != nil {
		edit(files)
	}
	statedSettings.Store(seed, record.SettingsManifest(false)) // the one before says nothing
	t.Cleanup(func() { statedSettings.Delete(seed) })
	w = newRetireWorld(t, seed, 1)
	w.disk.Simulator = diskWith(t, files)
	w.again()
	hash := ptHash(t, w.authority)
	if hash == theirs.manifest.Authority || w.authority.Closure != old.authority.Closure {
		t.Fatal("the same authority, or another closure")
	}
	w.nodes[roleA].r.roles.inherited.Store(&succession{hash: hash, before: []record.Hash{theirs.manifest.Authority}})
	return w, theirs
}

func theirArtifacts(k publishedCheckpoint) map[record.Hash]bool {
	out := map[record.Hash]bool{k.manifest.Baseline.SHA256: true}
	for _, r := range k.whole.Ranges {
		out[r.Artifact.SHA256] = true
	}
	return out
}

func (w *retireWorld) namesNoneOf(theirs map[record.Hash]bool) publishedCheckpoint {
	w.t.Helper()
	k := w.newest()
	if theirs[k.manifest.Baseline.SHA256] {
		w.t.Fatal("their baseline")
	}
	for _, r := range k.whole.Ranges {
		if theirs[r.Artifact.SHA256] {
			w.t.Fatalf("it names their claims %d to %d", r.First, r.Last)
		}
	}
	return k
}

func TestReviewLineageNeverRestsOnTheirClaims(t *testing.T) {
	for _, kept := range []bool{true, false} {
		w, theirs := overTheirs(t, 9871, nil)
		names := theirArtifacts(theirs)
		first := func() { w.fed(3); w.mustPass(w.p) } // slot 3, below their slot 7
		if kept {
			w.without(first)
		} else {
			first()
		}
		live := len(w.live())
		if err := w.p.closeStore(); err != nil {
			t.Fatal(err)
		}
		k := w.namesNoneOf(names)
		w.holds(k, w.ledger)
		digest := *k.manifest.Predecessor
		t.Logf("kept %v: first at %d behind theirs at %d (%x), live %d", kept, k.serial(), theirs.serial(), digest[:4], live)
		if (live > 0) != kept {
			t.Fatalf("the view has %d claims; kept: %v", live, w.p.observed().Kept)
		}
		// Its baseline goes bad while no producer runs: none remembers the list.
		w.again()
		if damage(t, w.disk.Simulator, k.manifest.Baseline.Name, nil) != 1 {
			t.Fatal("no baseline")
		}
		w.fed(6) // to slot 9, above theirs
		err := w.p.pass(t.Context())
		t.Logf("over the damage: %v; live %v", err, w.live())
		_ = w.p.closeStore()
		if !kept {
			if err == nil || len(w.live()) != 6 {
				t.Fatalf("claims 1 to 3 are nowhere, and it went on: %v, %v", err, w.live())
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		k = w.namesNoneOf(names)
		w.holds(k, w.ledger)
		w.fed(2)
		w.mustPass(w.p)
		_ = w.p.closeStore()
		w.holds(w.namesNoneOf(names), w.ledger)
	}
}

func TestReviewLineageDamagedOldOne(t *testing.T) {
	t.Run("damage before the first of the new", func(t *testing.T) {
		for _, what := range []string{"baseline gone", "baseline bytes", "manifest bytes"} {
			w, _ := overTheirs(t, 9872, func(files map[string]string) {
				for name, data := range maps.Clone(files) {
					base, manifest := strings.HasPrefix(data, "HFSNBASE"), strings.Contains(name, "/manifest-")
					switch {
					case base && what == "baseline gone":
						delete(files, name)
					case base && what == "baseline bytes", manifest && what == "manifest bytes":
						b := []byte(data)
						b[len(b)/2] ^= 1
						files[name] = string(b)
					}
				}
			})
			w.fed(3)
			var err error
			for range 3 {
				err = w.p.pass(t.Context())
			}
			t.Logf("%s: %v; live %v", what, err, w.live())
			if err != nil && len(w.live()) != 3 {
				t.Fatal("claims went without a checkpoint")
			}
		}
	})
	t.Run("the old manifest after the first of the new", func(t *testing.T) {
		w, theirs := overTheirs(t, 9873, nil)
		w.fed(3)
		w.mustPass(w.p)
		_ = w.p.closeStore()
		w.again()
		if damage(t, w.disk.Simulator, "manifest-"+hexHashOf(*w.newest().manifest.Predecessor), nil) != 1 {
			t.Fatal("no manifest")
		}
		t.Logf("same slot: %v", w.p.pass(t.Context()))
		w.fed(1)
		err := w.p.pass(t.Context())
		t.Logf("one more slot: %v; live %v", err, w.live())
		_ = w.p.closeStore()
		if err != nil {
			t.Fatal(err)
		}
		w.holds(w.namesNoneOf(theirArtifacts(theirs)), w.ledger)
	})
}

func hexHashOf(h record.Hash) string {
	const digits = "0123456789abcdef"
	var b strings.Builder
	for _, x := range h {
		b.WriteByte(digits[x>>4])
		b.WriteByte(digits[x&15])
	}
	return b.String()
}
