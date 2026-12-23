package storage

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"reflect"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/index"
)

// Storage step S4a, commit A1 (docs/design/Storage-core-S4-plan.md 2.1, 3,
// and review m55 round 1, point 2): Apply is to install an operation
// locally (only the keys it touches) instead of copying and rechecking the
// whole catalog. These tests pin the catalog result of every accepted and
// every refused operation against the full algorithm, so a local apply
// (an overlay merged on success) cannot drift from it, and they measure
// whether the work of one operation grows with the catalog.

// catalogState is the authoritative catalog of a store: every key an
// operation may write (objects, names, pins, retired allocations).
type catalogState struct {
	Objects map[fsapi.ObjectID]Object
	Entries map[entryKey]Entry
	Pins    map[fsapi.UUID]Pin
	Retired map[fsapi.ObjectID]Descriptor
}

func catalogOf(s *Store) catalogState {
	c := mapsOf(s)
	return normCatalog(catalogState{c.objects, c.entries, c.pins, c.retired})
}

// normCatalog gives empty text and references one form (nil), as the
// index records do.
func normCatalog(c catalogState) catalogState {
	for id, o := range c.Objects {
		c.Objects[id] = normObject(o)
	}
	return c
}

// referenceApply is the full algorithm: install the operation and check the
// primitive as Apply does, then merge the overlay into a copy of the whole
// catalog and run the full check of every key (mapCatalog.validate). It is the
// oracle for the local check of the touched keys; it never changes s.
func referenceApply(s *Store, op Operation) (catalogState, error) {
	op = cloneOperation(op)
	v := &view{base: s, ov: &overlay{objects: map[fsapi.ObjectID]Object{}, gone: map[fsapi.ObjectID]bool{},
		entries: map[entryKey]Entry{}, pins: map[fsapi.UUID]Pin{}, retired: map[fsapi.ObjectID]Descriptor{}}}
	if err := v.install(op); err != nil {
		return catalogState{}, err
	}
	if err := v.validatePrimitive(op); err != nil {
		return catalogState{}, err
	}
	next := mapsOf(s)
	for id := range v.ov.gone {
		delete(next.objects, id)
	}
	maps.Copy(next.objects, v.ov.objects)
	maps.Copy(next.entries, v.ov.entries)
	maps.Copy(next.pins, v.ov.pins)
	maps.Copy(next.retired, v.ov.retired)
	if err := next.validate(); err != nil {
		return catalogState{}, err
	}
	return normCatalog(catalogState{next.objects, next.entries, next.pins, next.retired}), nil
}

// differential applies op to the store and to the oracle and demands the
// same accept or refuse, the same catalog after it, and running totals and
// name order equal to a full recount. It returns whether op was accepted.
func differential(t *testing.T, f *fixture, label string, op Operation) bool {
	t.Helper()
	want, wantErr := referenceApply(f.store, op)
	before := catalogOf(f.store)
	err := f.store.Apply(t.Context(), op)
	if (err == nil) != (wantErr == nil) {
		t.Fatalf("%s: Apply returned %v, the full algorithm %v", label, err, wantErr)
	}
	got := catalogOf(f.store)
	if err != nil {
		want = before
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s (apply error %v): catalog differs from the full algorithm", label, err)
	}
	if verr := verifyRunning(f.store); verr != nil {
		t.Fatalf("%s (apply error %v): running index: %v", label, err, verr)
	}
	return err == nil
}

func (f *fixture) pin(id fsapi.ObjectID, pin fsapi.UUID) Operation {
	op := f.op(HandlePin, id)
	op.Pins = []PinChange{{After: Pin{ID: pin, Object: id, Generation: uuid(7001), Incarnation: uuid(7002), Active: true}}}
	return op
}

func (f *fixture) release(pin fsapi.UUID) Operation {
	old := f.catalog().pins[pin]
	op := f.op(HandleRelease, old.Object)
	after := old
	after.Active = false
	op.Pins = []PinChange{{Before: &old, After: after}}
	return op
}

func (f *fixture) setattr(id fsapi.ObjectID, mode uint16) Operation {
	op := f.op(Setattr, id)
	c := edit(f.get(id))
	c.After.Attr.Mode = mode
	op.Objects = []ObjectChange{c}
	return op
}

// invalidVariants returns invalid forms of a valid operation, one per
// refusal branch of installCatalog and validatePrimitive that can apply to
// its kind. Each must be refused and leave the catalog unchanged.
func invalidVariants(f *fixture, op Operation) map[string]Operation {
	out := map[string]Operation{}
	add := func(name string, change func(*Operation) bool) {
		o := cloneOperation(op)
		if change(&o) {
			out[name] = o
		}
	}
	add("objects/duplicate-edit", func(o *Operation) bool {
		if len(o.Objects) == 0 {
			return false
		}
		o.Objects = append(o.Objects, o.Objects[len(o.Objects)-1])
		return true
	})
	add("objects/foreign-home", func(o *Operation) bool {
		if len(o.Objects) == 0 {
			return false
		}
		o.Objects[0].After.Attr.Object.Home = uuid(950)
		return true
	})
	add("objects/stale-before", func(o *Operation) bool {
		for i := range o.Objects {
			if o.Objects[i].Before != 0 {
				o.Objects[i].Before++
				return true
			}
		}
		return false
	})
	add("objects/revision-skip", func(o *Operation) bool {
		if len(o.Objects) == 0 {
			return false
		}
		o.Objects[len(o.Objects)-1].After.Attr.Revision += 2
		return true
	})
	add("objects/ledger-skip", func(o *Operation) bool {
		for i := range o.Objects {
			if o.Objects[i].Before != 0 {
				o.Objects[i].After.LedgerRevision += 2
				return true
			}
		}
		return false
	})
	add("objects/references-without-ledger", func(o *Operation) bool {
		for i, c := range o.Objects {
			if c.Before != 0 && c.After.Attr.Kind == fsapi.Regular {
				old := f.catalog().objects[c.After.Attr.Object]
				o.Objects[i].After.LedgerRevision = old.LedgerRevision
				o.Objects[i].After.References = append(slices.Clone(c.After.References), Reference{f.config.Root, "phantom", 99})
				return true
			}
		}
		return false
	})
	add("objects/nlink-without-ledger", func(o *Operation) bool {
		for i, c := range o.Objects {
			if c.Before != 0 && c.After.Attr.Kind == fsapi.Regular {
				old := f.catalog().objects[c.After.Attr.Object]
				o.Objects[i].After.LedgerRevision = old.LedgerRevision
				o.Objects[i].After.References = slices.Clone(old.References)
				o.Objects[i].After.Attr.Nlink = old.Attr.Nlink + 1
				return true
			}
		}
		return false
	})
	// A payload edit that also drops one of the file's references: only the
	// name it leaves behind (still pointing at the file) can refuse it.
	add("ledger/reference-dropped", func(o *Operation) bool {
		if o.Kind != Write && o.Kind != Truncate {
			return false
		}
		c := &o.Objects[0]
		if len(c.After.References) == 0 {
			return false
		}
		c.After.LedgerRevision++
		c.After.References = slices.Clone(c.After.References[1:])
		c.After.Attr.Nlink--
		return true
	})
	// A payload edit that also claims a name that does not point at it.
	add("ledger/reference-claimed", func(o *Operation) bool {
		if o.Kind != Write && o.Kind != Truncate {
			return false
		}
		c := &o.Objects[0]
		for k, e := range f.catalog().entries {
			if e.Target != nil && *e.Target != c.After.Attr.Object && k.parent == f.config.Root {
				c.After.LedgerRevision++
				c.After.References = append(slices.Clone(c.After.References), Reference{k.parent, k.name, e.Revision})
				slices.SortFunc(c.After.References, compareRef)
				c.After.Attr.Nlink++
				return true
			}
		}
		return false
	})
	add("objects/creation-descriptor", func(o *Operation) bool {
		for i, c := range o.Objects {
			if c.Before == 0 {
				o.Objects[i].After.Descriptor.Creation = uuid(951)
				return true
			}
		}
		return false
	})
	add("objects/create-retired", func(o *Operation) bool {
		for i, c := range o.Objects {
			if c.Before != 0 {
				continue
			}
			for id := range f.catalog().retired {
				o.Objects[i].After.Descriptor.Object = id
				o.Objects[i].After.Attr.Object = id
				o.Object = id
				if len(o.Entries) == 1 {
					o.Entries[0].After.Target = &id
				}
				return true
			}
		}
		return false
	})
	add("objects/size-on-non-write", func(o *Operation) bool {
		if o.Kind == Write || o.Kind == Truncate {
			return false
		}
		for i, c := range o.Objects {
			if c.Before != 0 && c.After.Attr.Kind == fsapi.Regular {
				o.Objects[i].After.Attr.Size++
				return true
			}
		}
		return false
	})
	add("objects/text-change", func(o *Operation) bool {
		for i, c := range o.Objects {
			if c.Before != 0 {
				o.Objects[i].After.Text = []byte("changed")
				return true
			}
		}
		return false
	})
	add("objects/stray-on-pin-or-reclaim", func(o *Operation) bool {
		if o.Kind != HandlePin && o.Kind != HandleRelease && o.Kind != Reclaim {
			return false
		}
		o.Objects = []ObjectChange{edit(f.get(f.config.Root))}
		return true
	})
	add("entries/duplicate-edit", func(o *Operation) bool {
		if len(o.Entries) == 0 {
			return false
		}
		o.Entries = append(o.Entries, o.Entries[0])
		return true
	})
	add("entries/stale-before", func(o *Operation) bool {
		if len(o.Entries) == 0 {
			return false
		}
		o.Entries[0].Before.Revision++
		o.Entries[0].After.Revision++
		return true
	})
	add("entries/revision-skip", func(o *Operation) bool {
		if len(o.Entries) == 0 {
			return false
		}
		o.Entries[len(o.Entries)-1].After.Revision++
		return true
	})
	add("entries/bad-name", func(o *Operation) bool {
		if len(o.Entries) == 0 {
			return false
		}
		o.Entries[0].Before.Name = "a/b"
		o.Entries[0].After.Name = "a/b"
		return true
	})
	add("entries/parent-not-edited", func(o *Operation) bool {
		if len(o.Entries) == 0 || len(o.Objects) < 2 {
			return false
		}
		o.Objects = o.Objects[1:]
		return true
	})
	add("entries/target-elsewhere", func(o *Operation) bool {
		for i, e := range o.Entries {
			if e.After.Target != nil {
				other := objectID(952)
				o.Entries[i].After.Target = &other
				return true
			}
		}
		return false
	})
	add("pins/on-other-kind", func(o *Operation) bool {
		if o.Kind == HandlePin || o.Kind == HandleRelease {
			return false
		}
		o.Pins = []PinChange{{After: Pin{ID: uuid(953), Object: f.config.Root, Generation: uuid(7001), Incarnation: uuid(7002), Active: true}}}
		return true
	})
	add("pins/duplicate", func(o *Operation) bool {
		if len(o.Pins) == 0 {
			return false
		}
		o.Pins = append(o.Pins, o.Pins[0])
		return true
	})
	add("pins/wrong-state", func(o *Operation) bool {
		if len(o.Pins) == 0 {
			return false
		}
		o.Pins[0].After.Active = !o.Pins[0].After.Active
		return true
	})
	add("pins/missing-object", func(o *Operation) bool {
		if len(o.Pins) == 0 || o.Pins[0].Before != nil {
			return false
		}
		o.Object = objectID(954)
		o.Pins[0].After.Object = o.Object
		return true
	})
	add("pins/reused-identity", func(o *Operation) bool {
		if o.Kind != HandlePin {
			return false
		}
		for id := range f.catalog().pins {
			o.Pins[0].After.ID = id
			return true
		}
		return false
	})
	add("primitive/expected-revision", func(o *Operation) bool {
		if o.Kind == Reclaim {
			o.ExpectedRevision++
		} else {
			o.ExpectedRevision = 1
		}
		return true
	})
	add("primitive/disguised-payload", func(o *Operation) bool {
		if o.Kind == Write || o.Kind == Truncate {
			return false
		}
		o.Data = []byte("x")
		return true
	})
	add("primitive/write-size", func(o *Operation) bool {
		if o.Kind != Write && o.Kind != Truncate {
			return false
		}
		o.Objects[0].After.Attr.Size++
		return true
	})
	add("primitive/setattr-nlink", func(o *Operation) bool {
		if o.Kind != Setattr {
			return false
		}
		o.Objects[0].After.Attr.Nlink++
		o.Objects[0].After.LedgerRevision++
		return true
	})
	add("primitive/setattr-parent", func(o *Operation) bool {
		if o.Kind != Setattr || o.Objects[0].After.Parent == nil {
			return false
		}
		p := *o.Objects[0].After.Parent
		p.Revision++
		p.EntryRevision++
		o.Objects[0].After.Parent = &p
		return true
	})
	add("primitive/wrong-kind", func(o *Operation) bool {
		switch o.Kind {
		case Unlink:
			o.Kind = Rmdir
		case Rmdir:
			o.Kind = Unlink
		case Create:
			o.Kind = Mkdir
		case Link:
			o.Kind = Create
		default:
			return false
		}
		return true
	})
	add("reclaim/missing", func(o *Operation) bool {
		if o.Kind != Reclaim {
			return false
		}
		o.Object = objectID(955)
		return true
	})
	add("reclaim/root", func(o *Operation) bool {
		if o.Kind != Reclaim {
			return false
		}
		r := f.get(f.config.Root)
		o.Object, o.ExpectedRevision, o.ExpectedLedgerRevision = f.config.Root, r.Attr.Revision, r.LedgerRevision
		return true
	})
	return out
}

// busyReclaims returns reclaims that the catalog must refuse as Busy: of a
// linked object, of a pinned unlinked object, and of a removed directory
// that still holds a live name.
func busyReclaims(f *fixture) map[string]Operation {
	out := map[string]Operation{}
	ids := make([]fsapi.ObjectID, 0, len(f.catalog().objects))
	for id := range f.catalog().objects {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i].Allocation.String() < ids[j].Allocation.String() })
	for _, id := range ids {
		if id == f.config.Root {
			continue
		}
		o := f.catalog().objects[id]
		pinned := false
		for _, p := range f.catalog().pins {
			pinned = pinned || p.Active && p.Object == id
		}
		switch {
		case o.Attr.Nlink != 0 && out["busy/linked"].Kind == 0:
			out["busy/linked"] = f.op(Reclaim, id)
		case o.Attr.Nlink == 0 && pinned && out["busy/pinned"].Kind == 0:
			out["busy/pinned"] = f.op(Reclaim, id)
		}
	}
	return out
}

// TestApplyLocalMatchesFull runs seeded random sequences of valid
// operations (create, mkdir, write, truncate, link, unlink, rmdir, rename,
// setattr, pin, release, reclaim, duplicates) and, before each, every
// invalid variant of it. Apply and the full algorithm must agree on accept
// or refuse and on the whole catalog after each step, and the running index
// must equal a full recount. Then it checks that the work of one Apply does
// not grow with the catalog (red until local apply, commit A3).
func TestApplyLocalMatchesFull(t *testing.T) {
	branches := map[string]bool{}
	for _, seed := range []uint64{1, 77, 0x5eed} {
		t.Run(fmt.Sprintf("seed%x", seed), func(t *testing.T) {
			f := fixtureFor(t, "simulator")
			rng := rand.New(rand.NewPCG(seed, seed^0x55))
			next := uint64(100)
			var history []Operation
			pins := []fsapi.UUID{}
			unlinked := []fsapi.ObjectID{}
			for step := range 160 {
				op, ok := randomOperation(f, rng, &next, &pins, &unlinked)
				if !ok {
					continue
				}
				for name, bad := range invalidVariants(f, op) {
					if differential(t, f, fmt.Sprintf("step %d kind %d %s", step, op.Kind, name), bad) {
						t.Fatalf("step %d kind %d: invalid variant %s accepted", step, op.Kind, name)
					}
					branches[name] = true
				}
				for name, bad := range busyReclaims(f) {
					if differential(t, f, fmt.Sprintf("step %d %s", step, name), bad) {
						t.Fatalf("step %d: %s accepted", step, name)
					}
					branches[name] = true
				}
				if !differential(t, f, fmt.Sprintf("step %d kind %d", step, op.Kind), op) {
					t.Fatalf("step %d kind %d: valid operation refused", step, op.Kind)
				}
				history = append(history, op)
				// A retried old slot is an exact duplicate: accepted, no change.
				old := history[rng.IntN(len(history))]
				if !differentialDuplicate(t, f, old) {
					t.Fatalf("step %d: duplicate of slot %d refused", step, old.Position.Sequence)
				}
			}
		})
	}
	for _, name := range []string{"objects/duplicate-edit", "objects/stale-before", "objects/references-without-ledger", "objects/nlink-without-ledger",
		"objects/create-retired", "objects/stray-on-pin-or-reclaim", "entries/parent-not-edited", "pins/reused-identity", "pins/missing-object",
		"primitive/setattr-nlink", "primitive/setattr-parent", "primitive/wrong-kind", "reclaim/root", "busy/linked", "busy/pinned",
		"ledger/reference-dropped", "ledger/reference-claimed"} {
		if !branches[name] {
			t.Errorf("refusal branch %s was never exercised", name)
		}
	}
	if t.Failed() {
		return
	}
	work := applyWork(t, Write, 16, 2048)
	reportWork(t, "write", work)
}

// differentialDuplicate retries an applied slot: Apply must accept it
// without changing the catalog.
func differentialDuplicate(t *testing.T, f *fixture, op Operation) bool {
	t.Helper()
	before := catalogOf(f.store)
	if err := f.store.Apply(t.Context(), op); err != nil {
		return false
	}
	if !reflect.DeepEqual(catalogOf(f.store), before) {
		t.Fatalf("duplicate of slot %d changed the catalog", op.Position.Sequence)
	}
	return true
}

func randomOperation(f *fixture, rng *rand.Rand, next *uint64, pins *[]fsapi.UUID, unlinked *[]fsapi.ObjectID) (Operation, bool) {
	var files, dirs, emptyDirs []string
	for k, e := range f.catalog().entries {
		if k.parent != f.config.Root || e.Target == nil {
			continue
		}
		o := f.catalog().objects[*e.Target]
		if o.Attr.Kind == fsapi.Directory {
			dirs = append(dirs, k.name)
			empty := true
			for c, ce := range f.catalog().entries {
				empty = empty && !(c.parent == o.Attr.Object && ce.Target != nil)
			}
			if empty {
				emptyDirs = append(emptyDirs, k.name)
			}
		} else {
			files = append(files, k.name)
		}
	}
	sort.Strings(files)
	sort.Strings(dirs)
	sort.Strings(emptyDirs)
	target := func(name string) fsapi.ObjectID {
		return *f.catalog().entries[entryKey{f.config.Root, name}].Target
	}
	newName := func() string { *next++; return fmt.Sprintf("n%d", *next) }
	switch rng.IntN(12) {
	case 0, 1:
		*next++
		return f.create(newName(), fsapi.Regular, objectID(*next+1000)), true
	case 2:
		*next++
		return f.create(newName(), fsapi.Directory, objectID(*next+1000)), true
	case 3:
		if len(files) == 0 {
			return Operation{}, false
		}
		data := make([]byte, 1+rng.IntN(64))
		for i := range data {
			data[i] = byte(rng.Uint32())
		}
		return f.write(target(files[rng.IntN(len(files))]), int64(rng.IntN(64)), data), true
	case 4:
		if len(files) == 0 {
			return Operation{}, false
		}
		return f.truncate(target(files[rng.IntN(len(files))]), int64(rng.IntN(96))), true
	case 5:
		if len(files) == 0 {
			return Operation{}, false
		}
		return f.link(target(files[rng.IntN(len(files))]), newName()), true
	case 6:
		if len(files) == 0 {
			return Operation{}, false
		}
		name := files[rng.IntN(len(files))]
		id := target(name)
		op := f.unlink(name)
		if f.catalog().objects[id].Attr.Nlink == 1 {
			*unlinked = append(*unlinked, id)
		}
		return op, true
	case 7:
		if len(emptyDirs) == 0 {
			return Operation{}, false
		}
		name := emptyDirs[rng.IntN(len(emptyDirs))]
		*unlinked = append(*unlinked, target(name))
		return f.unlink(name), true
	case 8:
		all := append(slices.Clone(files), dirs...)
		if len(all) == 0 {
			return Operation{}, false
		}
		from := all[rng.IntN(len(all))]
		to := newName()
		// Sometimes replace an existing name of the same kind.
		same := files
		if f.catalog().objects[target(from)].Attr.Kind == fsapi.Directory {
			same = emptyDirs
		}
		if len(same) > 1 && rng.IntN(3) == 0 {
			if pick := same[rng.IntN(len(same))]; pick != from {
				to = pick
				replaced := target(pick)
				if o := f.catalog().objects[replaced]; o.Attr.Kind == fsapi.Directory || o.Attr.Nlink == 1 {
					*unlinked = append(*unlinked, replaced)
				}
			}
		}
		return f.rename(from, to), true
	case 9:
		all := append(slices.Clone(files), dirs...)
		if len(all) == 0 {
			return Operation{}, false
		}
		return f.setattr(target(all[rng.IntN(len(all))]), uint16(rng.IntN(0o777))), true
	case 10:
		if len(files) > 0 && (len(*pins) == 0 || rng.IntN(2) == 0) {
			*next++
			id := uuid(*next + 5000)
			*pins = append(*pins, id)
			return f.pin(target(files[rng.IntN(len(files))]), id), true
		}
		for i, id := range *pins {
			if p := f.catalog().pins[id]; p.Active {
				*pins = slices.Delete(*pins, i, i+1)
				return f.release(id), true
			}
		}
		return Operation{}, false
	default:
		for i, id := range *unlinked {
			o, ok := f.catalog().objects[id]
			if !ok || o.Attr.Nlink != 0 || len(o.References) != 0 {
				continue
			}
			busy := false
			for _, p := range f.catalog().pins {
				busy = busy || p.Active && p.Object == id
			}
			if busy {
				continue
			}
			*unlinked = slices.Delete(*unlinked, i, i+1)
			return f.op(Reclaim, id), true
		}
		return Operation{}, false
	}
}

// opWork is the measured work of one Apply at a small and a large catalog.
type opWork struct {
	smallBytes, largeBytes uint64
	smallReads, largeReads int64
	smallTime, largeTime   time.Duration
	rounds                 int // of time samples, workMinRounds to workRounds
}

// workSamples is how many Applies one round measures per catalog size,
// workMinRounds how many rounds always run, and workRounds how many the
// time may take to come within its bound.
const (
	workSamples   = 15
	workMinRounds = 3
	workRounds    = 10
)

// applyWork builds catalogs of small and large other files and measures one
// Apply of kind there. Bytes allocated (median: a copy of the catalog shows
// at once) and index records read by this store's catalog (median: a scan
// of the catalog shows at once, and no other test touches this store's
// index) are the strict bounds. Time is the fastest of the samples (task
// c65): parallel load and -race only add to a sample, so the minimum is the
// closest to the Apply's own work, where the median of a loaded run moved
// 268 us -> 1.3 ms.
//
// The counts come from the first round only. A time over its bound is
// measured again, both sizes in turn with a growing pause between rounds
// (5 s in all), and each minimum is kept over all rounds (task 3c5): load
// leaves some sample alone sooner or later, but no sample of an Apply that
// walks the catalog is faster than the walk. A time within its bound counts
// only after workMinRounds: the small catalog's minimum sets the bound, and
// load on its first round alone would raise it over a real walk (task ic5).
func applyWork(t *testing.T, kind Kind, small, large int) opWork {
	t.Helper()
	return applyWorkWith(t, kind, small, large, nil)
}

// applyWorkWith is applyWork with extra, when set, run in every timed Apply.
func applyWorkWith(t *testing.T, kind Kind, small, large int, extra func(*workRun)) opWork {
	t.Helper()
	w := opWork{rounds: 1}
	s := newWorkRun(t, kind, small, extra)
	w.smallBytes, w.smallReads, w.smallTime = s.round()
	l := newWorkRun(t, kind, large, extra)
	w.largeBytes, w.largeReads, w.largeTime = l.round()
	for pause := 10 * time.Millisecond; w.rounds < workMinRounds || w.timeOver() != "" && w.rounds < workRounds; pause *= 2 {
		time.Sleep(pause)
		_, _, st := s.round()
		_, _, lt := l.round()
		w.smallTime, w.largeTime = min(w.smallTime, st), min(w.largeTime, lt)
		w.rounds++
	}
	return w
}

// countingIndex counts the records read through View by one store's
// catalog: every Get and every record a Scan visits, outside the meta
// bucket (the committer reads the checkpoint state there on its own
// goroutine). Writes (Update) are the committer's and are not counted.
type countingIndex struct {
	index.Index
	read atomic.Int64
}

func (c *countingIndex) View(fn func(index.Reader) error) error {
	return c.Index.View(func(r index.Reader) error { return fn(countingReader{r, &c.read}) })
}

type countingReader struct {
	index.Reader
	read *atomic.Int64
}

func (r countingReader) Get(bucket string, key []byte) ([]byte, bool, error) {
	if bucket != index.Meta {
		r.read.Add(1)
	}
	return r.Reader.Get(bucket, key)
}

func (r countingReader) Scan(bucket string, prefix, from []byte, limit int, fn func(key, value []byte) error) error {
	return r.Reader.Scan(bucket, prefix, from, limit, func(k, v []byte) error {
		if bucket != index.Meta {
			r.read.Add(1)
		}
		return fn(k, v)
	})
}

// countIndexReads commits f's layer to the index, so the catalog built so
// far is read from the index (a scan of it is counted; one of the
// in-memory layer would not be), and puts a countingIndex under f's
// catalog. The flush waits for the commit's goroutine (it reads the
// index); the swap holds the store's lock, which every later commit is
// started under.
func countIndexReads(f *fixture) *countingIndex {
	if err := f.store.flushLayer(f.t.Context(), false); err != nil {
		f.t.Fatal(err)
	}
	f.store.mu.Lock()
	defer f.store.mu.Unlock()
	c := &countingIndex{Index: f.store.cat.ix}
	f.store.cat.ix = c
	return c
}

// workRun is one store with others files, whose Applies of kind are measured.
type workRun struct {
	t      *testing.T
	f      *fixture
	ix     *countingIndex
	kind   Kind
	others int
	taken  int // Applies measured so far
	extra  func(*workRun)
}

func newWorkRun(t *testing.T, kind Kind, others int, extra func(*workRun)) *workRun {
	t.Helper()
	f := fixtureFor(t, "simulator")
	for i := range others {
		if err := f.store.Apply(t.Context(), f.create(fmt.Sprintf("o%05d", i), fsapi.Regular, objectID(uint64(10000+i)))); err != nil {
			t.Fatal(err)
		}
	}
	r := &workRun{t: t, f: f, ix: countIndexReads(f), kind: kind, others: others, extra: extra}
	r.apply(f.create("t", fsapi.Regular, objectID(500)))
	return r
}

func (r *workRun) apply(op Operation) {
	if err := r.f.store.Apply(r.t.Context(), op); err != nil {
		r.t.Fatalf("kind %d: %v", op.Kind, err)
	}
}

// round measures workSamples Applies: the median bytes and reads, and the
// fastest time.
func (r *workRun) round() (uint64, int64, time.Duration) {
	r.t.Helper()
	var bytes []uint64
	var reads []int64
	var times []time.Duration
	for range workSamples {
		op := prepareWork(r.t, r.f, r.kind, uint64(501+r.taken), r.apply)
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		read := r.ix.read.Load()
		start := time.Now()
		r.apply(op)
		if r.extra != nil {
			r.extra(r)
		}
		elapsed := time.Since(start)
		reads = append(reads, r.ix.read.Load()-read)
		runtime.ReadMemStats(&after)
		bytes = append(bytes, after.TotalAlloc-before.TotalAlloc)
		times = append(times, elapsed)
		r.taken++
	}
	slices.Sort(bytes)
	slices.Sort(reads)
	return bytes[len(bytes)/2], reads[len(reads)/2], slices.Min(times)
}

// prepareWork returns workRun.round's measured operation of kind, the next
// one of file "t" (object 500), after applying what it needs; next is a
// fresh object number.
func prepareWork(t *testing.T, f *fixture, kind Kind, next uint64, apply func(Operation)) Operation {
	t.Helper()
	switch kind {
	case Write:
		return f.write(objectID(500), int64(next%16), []byte("0123456789abcdef"))
	case Rmdir:
		apply(f.create("d", fsapi.Directory, objectID(next)))
		return f.unlink("d")
	case Rename:
		if e, ok := f.name(f.config.Root, "t"); ok && e.Target != nil {
			return f.rename("t", "u")
		}
		return f.rename("u", "t")
	case Reclaim:
		apply(f.create("x", fsapi.Regular, objectID(next)))
		apply(f.unlink("x"))
		return f.op(Reclaim, objectID(next))
	}
	t.Fatalf("no work row for kind %d", kind)
	return Operation{}
}

// workTimeFactor and workTimeSlack bound the fastest large Apply against
// the fastest small one (task c65, measured in its commit).
const (
	workTimeFactor = 8
	workTimeSlack  = 100 * time.Microsecond
)

// applyKnownFailures marks operation kinds whose Apply work grows with the
// catalog today, with the step that fixes them. The write row turned on with
// local apply (S4a A3); rmdir, rename and reclaim turned on with the index
// catalog (S4b B4: ent and pinobj seeks, the directory link rule from the
// command's own change). None is left.
var applyKnownFailures = map[string]string{}

// reportWork applies the bounds. Strict, as counts are deterministic:
// allocated bytes within 2x+64 KiB (a copy of a 2048-file catalog is far
// above) and index records read within 2x+64 (a scan of the 2048 names is
// far above). Time, load-tolerant (task c65): the fastest large sample
// within workTimeFactor times the fastest small one plus workTimeSlack. A
// marked row over a bound is skipped as a known failure; a marked row
// within them fails on its counts and only logs on its time (a timing
// cannot prove a bound).
func reportWork(t *testing.T, row string, w opWork) {
	t.Helper()
	t.Logf("%s: allocated %d -> %d bytes, index records read %d -> %d, fastest of %d rounds of %d %v -> %v",
		row, w.smallBytes, w.largeBytes, w.smallReads, w.largeReads, w.rounds, workSamples, w.smallTime, w.largeTime)
	over := w.countsOver()
	if s := w.timeOver(); s != "" {
		over = append(over, s)
	}
	task, marked := applyKnownFailures[row]
	switch {
	case len(over) > 0 && marked:
		t.Skipf("known failure (%s): work of one %s Apply grows with the catalog: %s", task, row, strings.Join(over, "; "))
	case len(over) > 0:
		t.Fatalf("work of one %s Apply grows with the catalog: %s", row, strings.Join(over, "; "))
	case marked && row == "write":
		t.Fatalf("%s is now within its bound: remove its applyKnownFailures mark (%s)", row, task)
	case marked:
		t.Logf("%s looks within its bound; remove its mark (%s) when the change that fixes it lands", row, task)
	}
}

// countsOver names the strict bounds w is over.
func (w opWork) countsOver() []string {
	var over []string
	if w.largeBytes > 2*w.smallBytes+64<<10 {
		over = append(over, fmt.Sprintf("allocated %d -> %d bytes", w.smallBytes, w.largeBytes))
	}
	if w.largeReads > 2*w.smallReads+64 {
		over = append(over, fmt.Sprintf("index records read %d -> %d", w.smallReads, w.largeReads))
	}
	return over
}

// timeOver says how w is over the time bound, "" when it is within it.
func (w opWork) timeOver() string {
	if w.largeTime > workTimeFactor*w.smallTime+workTimeSlack {
		return fmt.Sprintf("fastest time %v -> %v", w.smallTime, w.largeTime)
	}
	return ""
}

// TestApplyWorkBoundedByCatalog: rows for rmdir, rename and reclaim, 16 vs
// 2048 other files (known failures until S4b B4, unmarked since).
func TestApplyWorkBoundedByCatalog(t *testing.T) {
	for _, row := range []struct {
		name string
		kind Kind
	}{{"rmdir", Rmdir}, {"rename", Rename}, {"reclaim", Reclaim}} {
		t.Run(row.name, func(t *testing.T) {
			reportWork(t, row.name, applyWork(t, row.kind, 16, 2048))
		})
	}
}
