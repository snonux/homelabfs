package storage

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/index"
)

// Storage step S4b, commit B3 (docs/design/Storage-core-S4-plan.md 2.2, 3):
// the maps and the interval layer run side by side. After every operation,
// accepted or refused, every read the layer serves is compared with the
// maps; cuts and commits are interleaved so reads cross the current layer,
// the closing layer and the index.

func normObject(o Object) Object {
	o = cloneObject(o)
	if len(o.Text) == 0 {
		o.Text = nil
	}
	if len(o.References) == 0 {
		o.References = nil
	}
	return o
}

// compareLayer returns the first read where the layer and the maps differ.
func compareLayer(s *Store, l *layered) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if l.err != nil {
		return fmt.Errorf("shadow write: %w", l.err)
	}
	for _, check := range []func(*Store, *layered) error{compareObjects, compareEntries, compareNames, comparePins, compareReceipts, compareOrphans, compareCounts} {
		if err := check(s, l); err != nil {
			return err
		}
	}
	if got, want := l.catalogTotals(), s.index.totals; got != want {
		return fmt.Errorf("totals: layer %+v maps %+v", got, want)
	}
	return nil
}

func compareObjects(s *Store, l *layered) error {
	for id, o := range s.objects {
		got, ok, err := l.object(id)
		if err != nil || !ok || !reflect.DeepEqual(normObject(got), normObject(o)) {
			return fmt.Errorf("object %v: %v %v", id.Allocation, ok, err)
		}
	}
	for id, d := range s.retired {
		got, ok, err := l.retiredAs(id)
		if err != nil || !ok || got != d {
			return fmt.Errorf("retired %v: %v %v", id.Allocation, ok, err)
		}
		if _, ok, err = l.object(id); ok || err != nil {
			return fmt.Errorf("retired %v still an object", id.Allocation)
		}
	}
	for _, id := range []fsapi.ObjectID{objectID(999999), {Home: uuid(77), Allocation: uuid(1)}} {
		if _, ok, err := l.object(id); ok || err != nil {
			return fmt.Errorf("absent object %v found", id)
		}
	}
	return nil
}

func compareEntries(s *Store, l *layered) error {
	for k, e := range s.entries {
		got, ok, err := l.entry(k)
		if err != nil || !ok || !reflect.DeepEqual(got, e) {
			return fmt.Errorf("entry %q: %v %v %+v", k.name, ok, err, got)
		}
	}
	if _, ok, err := l.entry(entryKey{s.config.Root, "never"}); ok || err != nil {
		return fmt.Errorf("absent name found")
	}
	return nil
}

// mapNames are the live names of dir from the maps, in raw byte order.
func mapNames(s *Store, dir fsapi.ObjectID) []string {
	var out []string
	for k, e := range s.entries {
		if k.parent == dir && e.Target != nil {
			out = append(out, k.name)
		}
	}
	slices.Sort(out)
	return out
}

func compareNames(s *Store, l *layered) error {
	for id, o := range s.objects {
		if o.Attr.Kind != fsapi.Directory {
			continue
		}
		want := mapNames(s, id)
		for _, after := range append([]string{""}, want...) {
			for _, limit := range []int{1, 2, 1024} {
				page, err := l.names(id, after, limit)
				var got []string
				for _, e := range page {
					if !reflect.DeepEqual(e, s.entries[entryKey{id, e.Name}]) {
						return fmt.Errorf("names of %v: entry %q differs", id.Allocation, e.Name)
					}
					got = append(got, e.Name)
				}
				from, _ := slices.BinarySearch(want, after)
				if after != "" {
					from++
				}
				if exp := want[from:][:min(limit, len(want)-from)]; err != nil || !slices.Equal(got, exp) {
					return fmt.Errorf("names of %v after %q limit %d: %q, want %q (%v)", id.Allocation, after, limit, got, exp, err)
				}
			}
		}
	}
	return nil
}

func comparePins(s *Store, l *layered) error {
	for id, p := range s.pins {
		if got, ok, err := l.pin(id); err != nil || !ok || got != p {
			return fmt.Errorf("pin %v: %v %v", id, ok, err)
		}
	}
	for id := range s.objects {
		var want []Pin
		for _, pid := range s.index.objectPins[id] {
			want = append(want, s.pins[pid])
		}
		slices.SortFunc(want, func(a, b Pin) int { return bytes.Compare(a.ID[:], b.ID[:]) })
		got, err := l.pinsOf(id)
		if err != nil || len(got) != len(want) || (len(want) > 0 && !reflect.DeepEqual(got, want)) {
			return fmt.Errorf("pins of %v: %v %v want %v", id.Allocation, err, got, want)
		}
	}
	return nil
}

func compareReceipts(s *Store, l *layered) error {
	for slot, r := range s.receipts {
		if got, ok, err := l.receipt(slot); err != nil || !ok || got != r {
			return fmt.Errorf("receipt %d: %v %v", slot, ok, err)
		}
		if got, ok, err := l.operationSlot(r.ID); err != nil || !ok || got != slot {
			return fmt.Errorf("operation %v: %d %v %v", r.ID, got, ok, err)
		}
	}
	if _, ok, err := l.receipt(uint64(len(s.receipts)) + 1); ok || err != nil {
		return fmt.Errorf("receipt past the end found")
	}
	return nil
}

func compareOrphans(s *Store, l *layered) error {
	var want []fsapi.ObjectID
	s.index.orphans.Ascend(func(id fsapi.ObjectID) bool { want = append(want, id); return true })
	cursors := append([]fsapi.ObjectID{{}, {Home: uuid(0xff)}}, want...)
	for _, after := range cursors {
		for _, limit := range []int{1, 3, 1 << 20} {
			got, err := l.orphans(after, limit)
			var exp []fsapi.ObjectID
			for _, id := range want {
				if lessID(after, id) < 0 && len(exp) < limit {
					exp = append(exp, id)
				}
			}
			if err != nil || !slices.Equal(got, exp) {
				return fmt.Errorf("orphans after %v limit %d: %v, want %v (%v)", after.Allocation, limit, got, exp, err)
			}
		}
	}
	return nil
}

// mapCounts are the records each bucket must hold, counted from the maps.
func mapCounts(s *Store) (map[string]int, int) {
	live, active := 0, 0
	for _, e := range s.entries {
		live += boolInt(e.Target != nil)
	}
	for _, p := range s.pins {
		active += boolInt(p.Active)
	}
	return map[string]int{
		index.Objects: len(s.objects), index.Entries: live, index.Tombs: len(s.entries) - live,
		index.Pins: len(s.pins), index.PinsByObject: len(s.pins), index.Retired: len(s.retired),
		index.Receipts: len(s.receipts), index.OperationIDs: len(s.receipts), index.Orphans: s.index.orphans.Len(),
	}, active
}

// compareCounts runs from the layer back to the maps: every bucket, scanned
// whole through the layers and the index, holds exactly the records the
// maps imply (the per-key checks above find each of them, so equal counts
// leave no room for an extra record), and the running counts, pin counts
// and active pins equal the maps'.
func compareCounts(s *Store, l *layered) error {
	want, active := mapCounts(s)
	for bucket, n := range want {
		got := 0
		if err := l.scan(bucket, nil, nil, 1<<30, func(string, []byte) { got++ }); err != nil {
			return err
		}
		if got != n || l.totals.records[bucket] != n {
			return fmt.Errorf("bucket %s: scanned %d, running %d, maps %d", bucket, got, l.totals.records[bucket], n)
		}
	}
	if l.totals.activePins != active {
		return fmt.Errorf("active pins: layer %d, maps %d", l.totals.activePins, active)
	}
	return nil
}

// layerIndexes are the index implementations the shadow runs on.
func layerIndexes(t *testing.T) map[string]func() index.Index {
	return map[string]func() index.Index{
		"model": func() index.Index { return index.NewModelLayout(false, index.V2) },
		"bolt": func() index.Index {
			ix, err := index.OpenBolt(filepath.Join(t.TempDir(), "catalog.db"), index.BoltOptions{NoSync: true, Layout: index.V2})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = ix.Close() })
			return ix
		},
	}
}

// runShadow drives a store with a shadow layer through seeded random
// operations (and their refused variants), moving the layer between tiers
// at random, and returns the first difference compareLayer finds.
func runShadow(t *testing.T, seed uint64, ix index.Index, blind string, slice, steps int) error {
	f := fixtureFor(t, "simulator")
	l := f.store.attachLayer(ix)
	l.blind, l.slice = blind, slice
	rng := rand.New(rand.NewPCG(seed, seed^0xb3))
	next, pins, unlinked := uint64(100), []fsapi.UUID{}, []fsapi.ObjectID{}
	for step := range steps {
		op, ok := shadowOperation(f, rng, &next, &pins, &unlinked)
		if !ok {
			continue
		}
		for _, bad := range invalidVariants(f, op) {
			_ = f.store.Apply(t.Context(), bad) // refused: neither maps nor layer change
		}
		if err := f.store.Apply(t.Context(), op); err != nil {
			t.Fatalf("step %d kind %d: %v", step, op.Kind, err)
		}
		if err := moveTiers(l, rng); err != nil {
			t.Fatal(err)
		}
		if err := compareLayer(f.store, l); err != nil {
			return fmt.Errorf("step %d kind %d: %w", step, op.Kind, err)
		}
	}
	return finalRecount(f.store, l)
}

// shadowOperation is randomOperation plus, now and then, a file created in
// a subdirectory, so names of other parents than the root are read too, and
// a file created under a removed name, so a name moves from tomb back to ent.
func shadowOperation(f *fixture, rng *rand.Rand, next *uint64, pins *[]fsapi.UUID, unlinked *[]fsapi.ObjectID) (Operation, bool) {
	if rng.IntN(5) == 0 {
		var removed []string
		for k, e := range f.store.entries {
			if k.parent == f.config.Root && e.Target == nil {
				removed = append(removed, k.name)
			}
		}
		if len(removed) > 0 {
			slices.Sort(removed)
			*next++
			return f.create(removed[rng.IntN(len(removed))], fsapi.Regular, objectID(*next+1000)), true
		}
	}
	if rng.IntN(6) == 0 {
		for _, name := range mapNames(f.store, f.config.Root) {
			e := f.store.entries[entryKey{f.config.Root, name}]
			if f.store.objects[*e.Target].Attr.Kind == fsapi.Directory {
				*next++
				return f.createAt(*e.Target, fmt.Sprintf("s%d", *next), fsapi.Regular, objectID(*next+1000)), true
			}
		}
	}
	op, ok := randomOperation(f, rng, next, pins, unlinked)
	if ok && op.Kind == Rename && sameObjectTwice(op) {
		// A rename of one hard link onto another link of the same object:
		// the generator builds two edits of one object, which Apply refuses.
		return Operation{}, false
	}
	return op, ok
}

func sameObjectTwice(op Operation) bool {
	seen := map[fsapi.ObjectID]bool{}
	for _, c := range op.Objects {
		if seen[c.After.Attr.Object] {
			return true
		}
		seen[c.After.Attr.Object] = true
	}
	return false
}

func moveTiers(l *layered, rng *rand.Rand) error {
	switch rng.IntN(4) {
	case 0:
		if l.closing == nil {
			return l.cut()
		}
	case 1:
		return l.commit()
	case 2:
		if err := l.commit(); err != nil {
			return err
		}
		return l.cut()
	}
	return nil
}

// finalRecount commits everything and checks that the running set digests
// equal a recount of the index, and that the index alone serves every read.
func finalRecount(s *Store, l *layered) error {
	if err := l.commit(); err != nil {
		return err
	}
	if err := l.cut(); err != nil {
		return err
	}
	if err := l.commit(); err != nil {
		return err
	}
	var got index.Digests
	if err := l.ix.View(func(r index.Reader) (e error) { got, e = index.Recount(r, index.V2); return }); err != nil {
		return err
	}
	if got != l.digests {
		return fmt.Errorf("running set digests differ from a recount")
	}
	return compareLayer(s, l)
}

func TestLayerMatchesMaps(t *testing.T) {
	for name, open := range layerIndexes(t) {
		for _, c := range []struct {
			seed  uint64
			slice int
		}{{3, scanSlice}, {0xb3, scanSlice}, {7, 3}} {
			t.Run(fmt.Sprintf("%s/seed%x/slice%d", name, c.seed, c.slice), func(t *testing.T) {
				if err := runShadow(t, c.seed, open(), "", c.slice, 160); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

// Each mutant, a layer whose reads skip the records of one bucket, must be
// caught by the differential.
func TestLayerDifferentialKillsMutants(t *testing.T) {
	for _, bucket := range []string{index.Objects, index.Entries, index.Tombs, index.Pins, index.PinsByObject, index.Retired, index.Receipts, index.OperationIDs, index.Orphans} {
		t.Run(bucket, func(t *testing.T) {
			if err := runShadow(t, 3, index.NewModelLayout(false, index.V2), bucket, scanSlice, 160); err == nil {
				t.Fatalf("mutant blind to %s survived", bucket)
			}
		})
	}
}

// A second cut before the first is committed is refused (the hard-limit
// wait of B4 is built on it); commit of nothing is a no-op.
func TestLayerCutWhilePending(t *testing.T) {
	l := newLayered(index.NewModelLayout(false, index.V2), uuid(1))
	if err := l.commit(); err != nil {
		t.Fatal(err)
	}
	if err := l.cut(); err != nil {
		t.Fatal(err)
	}
	if err := l.cut(); err != errCutPending {
		t.Fatalf("got %v", err)
	}
}

// Without attachLayer a store has no shadow, and Apply does not touch one.
func TestNoLayerByDefault(t *testing.T) {
	f := fixtureFor(t, "simulator")
	f.apply(f.create("a", fsapi.Regular, objectID(50)))
	if f.store.cat != nil {
		t.Fatal("store has a layer without attachLayer")
	}
}
