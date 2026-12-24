package normalnode

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/logicalview"
)

// Task 9d5, slice 6c5c: the newest checkpoint is made whole again without a new slot.

// theFiles are the files that the proof of a checkpoint reads.
var theFiles = []string{"claims", "baseline", "manifest", "manifest before", "CURRENT"}

// fileOf returns the file of the newest checkpoint on the disk that is called what. Of
// before are the files from before it was written, and among them the manifest before.
func (w *claimWorld) fileOf(what string, before map[string]string) string {
	w.t.Helper()
	found := ""
	for name, data := range diskFiles(w.t, w.disk) {
		_, old := before[name]
		is := false
		switch what {
		case "claims":
			is = !old && strings.HasPrefix(data, "HFSNCLMS")
		case "baseline":
			is = !old && strings.HasPrefix(data, "HFSNBASE")
		case "manifest":
			is = !old && strings.Contains(name, "/manifest-")
		case "manifest before":
			is = old && strings.Contains(name, "/manifest-")
		case "CURRENT":
			is = strings.HasSuffix(name, "/CURRENT")
		}
		if is && found != "" {
			w.t.Fatalf("%s and %s are both the %s", found, name, what)
		}
		if is {
			found = name
		}
	}
	if found == "" {
		w.t.Fatalf("no file is the %s", what)
	}
	return found
}

// publishDamaged publishes a checkpoint at the newest slot of which the file what went bad right after
// CURRENT named it: it is current, and nothing proves it. It returns the file and the disk
// as it would be without the damage.
func (w *claimWorld) publishDamaged(what string) (file string, whole map[string]string) {
	w.t.Helper()
	before := diskFiles(w.t, w.disk)
	step := func(op string) error {
		if !strings.HasPrefix(op, "syncdir ") || file != "" {
			return nil
		}
		now, current := diskFiles(w.t, w.disk), ""
		for name := range now {
			if strings.HasSuffix(name, "/CURRENT") {
				current = name
			}
		}
		// The pointer of an empty store comes first, with zeros for the digest.
		if now[current] == before[current] || now[current][48:80] == string(make([]byte, 32)) {
			return nil
		}
		whole, file = now, w.fileOf(what, before)
		damage(w.t, w.disk.Simulator, file, nil)
		return nil
	}
	w.disk.step.Store(&step)
	err := w.p.pass(w.t.Context())
	w.disk.step.Store(nil)
	if what == "CURRENT" && file != "" && err == nil {
		return file, whole // read back last, and healed in the same pass
	}
	if !errors.Is(err, errNotProven) || file == "" {
		w.t.Fatalf("damaged %q: %v", file, err)
	}
	return file, whole
}

// sameFiles wants the disk to have whole and nothing else but copies of damaged files.
func (w *claimWorld) sameFiles(whole map[string]string) {
	w.t.Helper()
	now := diskFiles(w.t, w.disk)
	maps.DeleteFunc(now, func(name, _ string) bool { return strings.Contains(name, "/damaged-") })
	if !maps.Equal(now, whole) {
		w.t.Fatal("not the files that were there before the damage")
	}
}

// Each file of the newest checkpoint is put right at the same cut: no new slot, no new
// checkpoint, the same bytes. The log names the file once.
func TestClientCheckpointAgainAtTheSameCut(t *testing.T) {
	for i, what := range theFiles {
		t.Run(what, func(t *testing.T) {
			w := newClaimWorld(t, 9600+uint64(i), 256)
			w.more(2)
			w.mustPass(w.p)
			w.more(2)
			var told reports
			w.p.report = told.add
			file, whole := w.publishDamaged(what)
			w.mustPass(w.p)
			w.provenAt(w.p, w.disk, 4)
			w.sameFiles(whole)
			if w.p.observed().Published != 2 {
				t.Fatal("a second checkpoint")
			}
			if all := told.list(); len(all) != 1 || !strings.Contains(all[0].Error(), file[strings.LastIndex(file, "/")+1:]) {
				t.Fatalf("told %v", all)
			}
			w.more(1)
			w.mustPass(w.p)
			w.judge(5, 2, 4, 5)
		})
	}
}

// A view that is full takes no write that would make the next checkpoint. Its last one is
// healed all the same.
func TestFullViewIsHealed(t *testing.T) {
	w := newClaimWorld(t, 9610, 256)
	file := w.file(roleC, "file")
	w.ledger = w.claims()
	if _, code := w.r9Writes(file, 100); code != fsapi.Unavailable {
		t.Fatal(code)
	}
	last := uint64(len(w.ledger))
	_, whole := w.publishDamaged("claims")
	w.mustPass(w.p)
	w.provenAt(w.p, w.disk, last)
	w.sameFiles(whole)
}

// A healing whose rename fails leaves the file damaged and the store open, and the next pass
// repeats it.
func TestHealingRenameFails(t *testing.T) {
	for i, what := range theFiles {
		t.Run(what, func(t *testing.T) {
			w := newClaimWorld(t, 9620+uint64(i), 256)
			w.more(2)
			w.mustPass(w.p)
			w.more(2)
			fails := 0
			if what != "CURRENT" {
				w.publishDamaged(what)
			}
			before := diskFiles(t, w.disk)
			name := ""
			step := func(op string) error {
				if what == "CURRENT" && name == "" && strings.HasPrefix(op, "syncdir ") {
					for n, data := range diskFiles(t, w.disk) {
						if strings.HasSuffix(n, "/CURRENT") && data != before[n] {
							name = n
							damage(t, w.disk.Simulator, n, nil)
						}
					}
					return nil
				}
				if strings.HasPrefix(op, "rename ") && !strings.Contains(op, "/damaged-") && (what != "CURRENT" || name != "") {
					fails++
					return errInjected
				}
				return nil
			}
			w.disk.step.Store(&step)
			err := w.p.pass(t.Context())
			w.disk.step.Store(nil)
			if !errors.Is(err, errInjected) || errors.Is(err, closurestore.ErrUncertain) || fails != 1 {
				t.Fatalf("%d renames failed: %v", fails, err)
			}
			store := w.p.store
			if _, ok, err := store.Current(); !ok || err != nil {
				t.Fatalf("the store is not open: %v", err)
			}
			w.mustPass(w.p)
			if w.p.store != store {
				t.Fatal("it was opened again")
			}
			w.provenAt(w.p, w.disk, 4)
		})
	}
}

// After an uncertain rename the store is opened again, also over damage that Open refuses.
func TestUncertainStoreOpensOverDamage(t *testing.T) {
	for i, what := range []string{"baseline", "manifest", "CURRENT"} {
		t.Run(what, func(t *testing.T) {
			w := newClaimWorld(t, 9630+uint64(i), 256)
			w.more(2)
			w.mustPass(w.p)
			w.more(2)
			before := map[string]string{}
			file := w.fileOf(what, before)
			step := func(op string) error {
				if strings.HasPrefix(op, "rename ") && strings.HasSuffix(op, "/CURRENT") {
					return errInjected
				}
				return nil
			}
			w.disk.step.Store(&step)
			err := w.p.pass(t.Context())
			w.disk.step.Store(nil)
			if !errors.Is(err, closurestore.ErrUncertain) {
				t.Fatal(err)
			}
			f, err := w.disk.Simulator.Open(t.Context(), file, os.O_RDWR, 0)
			if err != nil {
				t.Fatal(err)
			}
			if err := errors.Join(f.Truncate(t.Context(), 7), f.Close()); err != nil { // a wrong length
				t.Fatal(err)
			}
			w.mustPass(w.p)
			w.provenAt(w.p, w.disk, 4)
		})
	}
}

// The same cut gives the same bytes, whatever the view did meanwhile: a mark, a
// retirement, a read, or a slot of which only the request came. Otherwise nothing could be
// made again.
func TestCheckpointBytesAreTheSameAgain(t *testing.T) {
	w := newClaimWorld(t, 9640, 256)
	w.more(3)
	w.mustPass(w.p)
	k, list := w.r9Cut(3), w.p.list
	current, _, err := w.p.store.Current()
	if err != nil || list.of != current.Digest || list.cut != k {
		t.Fatalf("the list is of %x at %+v: %v", list.of, list.cut, err)
	}
	check := func(when string, claims bool) {
		t.Helper()
		var s logicalview.RecoveryState
		w.machine(func(cl *closure) {
			if s, err = cl.view.CheckpointState(t.Context(), k); err != nil {
				t.Fatal(err)
			}
		})
		b, err := baseline.New(w.authority, s)
		if err != nil {
			t.Fatal(err)
		}
		if b, err = b.WithRanges(list.ranges); err != nil {
			t.Fatal(err)
		}
		raw, _, err := b.Encode()
		if err != nil {
			t.Fatal(err)
		}
		if closurestore.Reference(raw) != current.Manifest.Baseline {
			t.Fatalf("%s: another baseline", when)
		}
		if !claims {
			return
		}
		raw, _, err = baseline.EncodeClaims(w.authority.Cluster, w.authority.Closure, w.ledger)
		if err != nil || closurestore.Reference(raw) != list.ranges[0].Artifact {
			t.Fatalf("%s: another claim artifact, %v", when, err)
		}
	}
	check("at once", true)
	if err := w.r9Turn(k); err != nil {
		t.Fatal(err)
	}
	check("after the marks", true)
	if err := w.r9Turn(k, 1, 2, 3); err != nil {
		t.Fatal(err)
	}
	check("after the retirement", false)
}

// If the ledger grew since, a damaged baseline comes out with another name. Then nothing is
// written, the error says so, and the next slot cures it.
func TestOtherBytesReplaceNothing(t *testing.T) {
	w := newClaimWorld(t, 9645, 256)
	w.more(3)
	w.publishDamaged("baseline")
	p := w.p
	right := p.list.ranges
	p.list.ranges = append([]baseline.Range(nil), right...)
	p.list.ranges[0].Artifact.ChunkRoot[0] ^= 1 // as good as any other difference
	before := diskFiles(t, w.disk)
	if err := p.pass(t.Context()); !errors.Is(err, errNotProven) || !errors.Is(err, errOtherBytes) {
		t.Fatal(err)
	}
	if !maps.Equal(before, diskFiles(t, w.disk)) {
		t.Fatal("something was written")
	}
	p.list = claimList{}
	if err := p.pass(t.Context()); !errors.Is(err, errNoList) || !maps.Equal(before, diskFiles(t, w.disk)) {
		t.Fatal(err)
	}
	w.more(1)
	w.mustPass(w.p)
	w.provenAt(w.p, w.disk, 4)
}

// With every claim retired the list of the claim artifacts is only in the newest baseline.
// If that goes bad, the next checkpoint takes it from memory (condition 10).
func TestRangesFromMemory(t *testing.T) {
	for _, first := range []uint64{1, 3} { // what the view gave up: all, or also what is left
		t.Run(fmt.Sprint("from ", first), func(t *testing.T) {
			w := newClaimWorld(t, 9650+first, 256)
			w.more(2)
			w.mustPass(w.p)
			w.more(2)
			before := diskFiles(t, w.disk)
			w.mustPass(w.p)
			w.retire(first, 4)
			damage(t, w.disk.Simulator, w.fileOf("baseline", before), nil)
			w.more(1)
			w.mustPass(w.p)
			w.provenAt(w.p, w.disk, 5)
			w.judge(5, 2, 4, 5)
		})
	}
}

// A healed claim artifact is read by the proof of the same pass, though the pass had read
// it before (finding A1): what goes bad right after the healing is not proven.
func TestHealedClaimsAreReadAgain(t *testing.T) {
	w := newClaimWorld(t, 9654, 256)
	w.more(3)
	w.mustPass(w.p) // it read the artifact, and nothing begins another pass here
	p, file := w.p, w.fileOf("claims", nil)
	current, _, err := p.store.Current()
	if err != nil {
		t.Fatal(err)
	}
	damage(t, w.disk.Simulator, file, nil)
	if err := p.again(t.Context(), w.authority, w.closureOfA(), p.store, current); err != nil {
		t.Fatal(err)
	}
	damage(t, w.disk.Simulator, file, nil)
	if err := p.prove(t.Context(), w.authority, p.store); !errors.Is(err, errNotProven) || !errors.Is(err, closurestore.ErrCorrupt) {
		t.Fatalf("proven without a look at the healed file: %v", err)
	}
	w.mustPass(p)
	w.provenAt(p, w.disk, 3)
}

// The remembered list says nothing about its artifacts: a damaged one ends publishing.
func TestRememberedListIsRead(t *testing.T) {
	w := newClaimWorld(t, 9655, 256)
	w.more(2)
	w.mustPass(w.p)
	w.retire(1, 2)
	for _, what := range []string{"baseline", "claims"} {
		damage(t, w.disk.Simulator, w.fileOf(what, nil), nil)
	}
	w.more(1)
	before := diskFiles(t, w.disk)
	if err := w.p.pass(t.Context()); !errors.Is(err, errLedger) || !maps.Equal(before, diskFiles(t, w.disk)) {
		t.Fatal(err)
	}
}

// A claim artifact of an earlier checkpoint is not made again: publishing stops, the error
// names file and slots, and nothing is written, with a new slot or without.
func TestOldClaimArtifactDamaged(t *testing.T) {
	w := newClaimWorld(t, 9660, 256)
	w.more(2)
	w.mustPass(w.p)
	old := w.fileOf("claims", nil)
	w.more(2)
	w.mustPass(w.p)
	w.retire(1, 2)
	damage(t, w.disk.Simulator, old, nil)
	before := diskFiles(t, w.disk)
	w.restart()
	name := old[strings.LastIndex(old, "/artifact-")+len("/artifact-"):]
	for _, slots := range []int{0, 1} {
		w.more(slots)
		for range 2 {
			err := w.p.pass(t.Context())
			if err == nil || !strings.Contains(err.Error(), name) || !strings.Contains(err.Error(), "slots 1 to 2") {
				t.Fatalf("%d new slots: %v", slots, err)
			}
			if !maps.Equal(before, diskFiles(t, w.disk)) || w.p.observed().ProvenCut != 0 {
				t.Fatalf("%d new slots: something was written, or is proven", slots)
			}
		}
	}
}

// If the view gave a claim of the newest artifact up, nobody can make that one again. The
// baseline has no claims and is healed; a damaged claim artifact stays and is named.
func TestNewestClaimsAreRetired(t *testing.T) {
	for _, what := range []string{"baseline", "claims"} {
		t.Run(what, func(t *testing.T) {
			w := newClaimWorld(t, 9670, 256)
			w.more(3)
			file, whole := w.publishDamaged(what)
			w.retire(2, 2)
			if what == "baseline" {
				w.mustPass(w.p)
				w.provenAt(w.p, w.disk, 3)
				w.sameFiles(whole)
				return
			}
			before := diskFiles(t, w.disk)
			if err := w.p.pass(t.Context()); !errors.Is(err, errNotProven) || !strings.Contains(err.Error(), "slots 1 to 3") {
				t.Fatal(err)
			}
			if !maps.Equal(before, diskFiles(t, w.disk)) {
				t.Fatalf("%s was written", file)
			}
		})
	}
}
