package storage

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/index"
)

// Storage step S4b (docs/design/Storage-core-S4-plan.md 2.2, 3): the
// store's catalog is the interval layer over the index (B4: no maps). After
// every operation, accepted or refused, every read the layer serves is
// compared with an independent model in maps that is moved by the accepted
// operations alone (mapCatalog.applyOp); cuts and commits run on the
// committer and are interleaved at random, so reads cross the current
// layer, the closing layer and the index.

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

// compareLayer returns the first read where the layer and the model differ.
func compareLayer(s *Store, m *mapCatalog) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.cat
	if l.err != nil {
		return fmt.Errorf("layer: %w", l.err)
	}
	for _, check := range []func(*mapCatalog, *layered) error{compareObjects, compareEntries, compareNames, comparePins, compareReceipts, compareOrphans, compareCounts} {
		if err := check(m, l); err != nil {
			return err
		}
	}
	if got, want := l.catalogTotals(), m.totals(); got != want {
		return fmt.Errorf("totals: layer %+v model %+v", got, want)
	}
	return nil
}

func compareObjects(s *mapCatalog, l *layered) error {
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

func compareEntries(s *mapCatalog, l *layered) error {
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

func compareNames(s *mapCatalog, l *layered) error {
	for id, o := range s.objects {
		if o.Attr.Kind != fsapi.Directory {
			continue
		}
		want := s.names(id)
		for _, after := range append([]string{""}, want...) {
			for _, limit := range []int{1, 2, 1024} {
				var got []string
				var bad error
				err := l.names(id, after, limit, func(e Entry) bool {
					if !reflect.DeepEqual(e, s.entries[entryKey{id, e.Name}]) {
						bad = fmt.Errorf("names of %v: entry %q differs", id.Allocation, e.Name)
					}
					got = append(got, e.Name)
					return true
				})
				if bad != nil {
					return bad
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

func comparePins(s *mapCatalog, l *layered) error {
	for id, p := range s.pins {
		if got, ok, err := l.pin(id); err != nil || !ok || got != p {
			return fmt.Errorf("pin %v: %v %v", id, ok, err)
		}
	}
	for id := range s.objects {
		var want []Pin
		for _, p := range s.pins {
			if p.Object == id {
				want = append(want, p)
			}
		}
		slices.SortFunc(want, func(a, b Pin) int { return bytes.Compare(a.ID[:], b.ID[:]) })
		got, err := l.pinsOf(id)
		if err != nil || len(got) != len(want) || (len(want) > 0 && !reflect.DeepEqual(got, want)) {
			return fmt.Errorf("pins of %v: %v %v want %v", id.Allocation, err, got, want)
		}
	}
	return nil
}

func compareReceipts(s *mapCatalog, l *layered) error {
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

func compareOrphans(s *mapCatalog, l *layered) error {
	want := s.orphans()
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

// mapCounts are the records each bucket must hold, counted from the model.
func mapCounts(s *mapCatalog) (map[string]int, int) {
	t := s.totals()
	return map[string]int{
		index.Objects: t.Objects, index.Entries: t.Names, index.Tombs: t.Removed,
		index.Pins: t.Pins, index.PinsByObject: t.Pins, index.Retired: t.Retired,
		index.Receipts: t.Receipts, index.OperationIDs: t.Receipts, index.Orphans: t.Orphans,
	}, t.ActivePins
}

// compareCounts runs from the layer back to the model: every bucket, scanned
// whole through the layers and the index, holds exactly the records the
// model implies (the per-key checks above find each of them, so equal
// counts leave no room for an extra record), and the running counts, pin
// counts and active pins equal the model's.
func compareCounts(s *mapCatalog, l *layered) error {
	want, active := mapCounts(s)
	for bucket, n := range want {
		got := 0
		if err := l.all(bucket, func(string, []byte) { got++ }); err != nil {
			return err
		}
		if got != n || l.totals.records[bucket] != n {
			return fmt.Errorf("bucket %s: scanned %d, running %d, model %d", bucket, got, l.totals.records[bucket], n)
		}
	}
	if l.totals.activePins != active {
		return fmt.Errorf("active pins: layer %d, model %d", l.totals.activePins, active)
	}
	return nil
}

// runShadow drives a store through seeded random operations (and their
// refused variants) on a backend ("simulator": the model index; "os":
// bbolt), with a small interval so the committer cuts on its own, and
// moves the layer between tiers at random. It returns the first difference
// compareLayer finds, or the first refusal of a valid operation (a mutant
// can make the store refuse one).
func runShadow(t *testing.T, seed uint64, backend, blind string, slice, steps int, interval int64) error {
	f := fixtureFor(t, backend)
	m := mapsOf(f.store)
	f.model = m
	f.store.mu.Lock()
	f.store.cat.blind, f.store.cat.slice, f.store.cat.trigger = blind, slice, triggerFor(interval)
	f.store.mu.Unlock()
	rng := rand.New(rand.NewPCG(seed, seed^0xb3))
	next, pins, unlinked := uint64(100), []fsapi.UUID{}, []fsapi.ObjectID{}
	for step := range steps {
		op, ok := shadowOperation(f, m, rng, &next, &pins, &unlinked)
		if !ok {
			continue
		}
		for _, bad := range invalidVariants(f, op) {
			_ = f.store.Apply(t.Context(), bad) // refused: nothing changes
		}
		if err := f.store.Apply(t.Context(), op); err != nil {
			return fmt.Errorf("step %d kind %d: %w", step, op.Kind, err)
		}
		m.applyOp(op)
		if err := moveTiers(t, f.store, rng); err != nil {
			t.Fatal(err)
		}
		if err := compareLayer(f.store, m); err != nil {
			return fmt.Errorf("step %d kind %d: %w", step, op.Kind, err)
		}
	}
	return finalRecount(t, f.store, m)
}

// shadowOperation is randomOperation plus, now and then, a file created in
// a subdirectory, so names of other parents than the root are read too, and
// a file created under a removed name, so a name moves from tomb back to ent.
func shadowOperation(f *fixture, m *mapCatalog, rng *rand.Rand, next *uint64, pins *[]fsapi.UUID, unlinked *[]fsapi.ObjectID) (Operation, bool) {
	if rng.IntN(5) == 0 {
		var removed []string
		for k, e := range m.entries {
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
		for _, name := range m.names(f.config.Root) {
			e := m.entries[entryKey{f.config.Root, name}]
			if m.objects[*e.Target].Attr.Kind == fsapi.Directory {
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

// moveTiers cuts (the committer runs on its own), waits for a commit, or
// flushes everything, at random.
func moveTiers(t *testing.T, s *Store, rng *rand.Rand) error {
	switch rng.IntN(4) {
	case 0:
		s.mu.Lock()
		if s.cat.job == nil {
			_, _ = s.startCommit(false)
		}
		s.mu.Unlock()
	case 1:
		s.waitCommitted()
	case 2:
		return s.flushLayer(t.Context(), false)
	}
	return nil
}

// payloadless drops the payload group, which the layer does not keep.
func payloadless(d index.Digests) index.Digests {
	d[index.Payload] = index.Digest{}
	return d
}

// finalRecount commits everything and checks that the running set digests
// equal a recount of the index, and that the index alone serves every read.
func finalRecount(t *testing.T, s *Store, m *mapCatalog) error {
	if err := s.flushLayer(t.Context(), false); err != nil {
		return err
	}
	var got index.Digests
	if err := s.idx.View(func(r index.Reader) (e error) { got, e = index.Recount(r, index.V2); return }); err != nil {
		return err
	}
	if payloadless(got) != payloadless(s.cat.digests) {
		return fmt.Errorf("running set digests differ from a recount")
	}
	s.mu.Lock()
	closing, current := s.cat.closing, s.cat.current.keys
	s.mu.Unlock()
	if closing != nil || current != 0 {
		return fmt.Errorf("layers not empty after a flush")
	}
	return compareLayer(s, m)
}

func TestLayerMatchesModel(t *testing.T) {
	for _, backend := range []string{"simulator", "os"} {
		for _, c := range []struct {
			seed     uint64
			slice    int
			interval int64
		}{{3, scanSlice, 0}, {0xb3, scanSlice, 4 << 10}, {7, 3, 4 << 10}, {11, 3, 0}} {
			t.Run(fmt.Sprintf("%s/seed%x/slice%d/interval%d", backend, c.seed, c.slice, c.interval), func(t *testing.T) {
				if err := runShadow(t, c.seed, backend, "", c.slice, 160, c.interval); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

// Each mutant, a layer whose reads skip the records of one bucket, must be
// caught by the differential.
func TestLayerDifferentialKillsMutants(t *testing.T) {
	for _, bucket := range catalogBuckets {
		t.Run(bucket, func(t *testing.T) {
			if err := runShadow(t, 3, "simulator", bucket, scanSlice, 160, 0); err == nil {
				t.Fatalf("mutant blind to %s survived", bucket)
			}
		})
	}
}

// A second cut before the first is committed is refused (the hard-limit
// wait is built on it).
func TestLayerCutWhilePending(t *testing.T) {
	l := newLayered(index.NewModelLayout(false, index.V2), uuid(1), objectID(1))
	if _, err := l.cut(false); err != nil {
		t.Fatal(err)
	}
	if _, err := l.cut(false); !errors.Is(err, errCutPending) {
		t.Fatalf("got %v", err)
	}
}
