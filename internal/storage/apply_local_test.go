package storage

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"reflect"
	"runtime"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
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
	c := s.copyCatalog()
	return catalogState{c.objects, c.entries, c.pins, c.retired}
}

// referenceApply is the full algorithm Apply ran before S4: copy the whole
// catalog, install, check the primitive against the pre-image and check the
// whole catalog. It is the oracle; it never changes s.
func referenceApply(s *Store, op Operation) (catalogState, error) {
	op = cloneOperation(op)
	next := s.copyCatalog()
	if err := next.referenceInstall(op); err != nil {
		return catalogState{}, err
	}
	if err := next.referencePrimitive(s, op); err != nil {
		return catalogState{}, err
	}
	if err := next.validateCatalog(); err != nil {
		return catalogState{}, err
	}
	return catalogState{next.objects, next.entries, next.pins, next.retired}, nil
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
	if _, verr := f.store.VerifyIndex(t.Context()); verr != nil {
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
	old := f.store.pins[pin]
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
				old := f.store.objects[c.After.Attr.Object]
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
				old := f.store.objects[c.After.Attr.Object]
				o.Objects[i].After.LedgerRevision = old.LedgerRevision
				o.Objects[i].After.References = slices.Clone(old.References)
				o.Objects[i].After.Attr.Nlink = old.Attr.Nlink + 1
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
			for id := range f.store.retired {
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
		for id := range f.store.pins {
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
	ids := make([]fsapi.ObjectID, 0, len(f.store.objects))
	for id := range f.store.objects {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i].Allocation.String() < ids[j].Allocation.String() })
	for _, id := range ids {
		if id == f.config.Root {
			continue
		}
		o := f.store.objects[id]
		pinned := false
		for _, p := range f.store.pins {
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
		"primitive/setattr-nlink", "primitive/setattr-parent", "primitive/wrong-kind", "reclaim/root", "busy/linked", "busy/pinned"} {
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
	for k, e := range f.store.entries {
		if k.parent != f.config.Root || e.Target == nil {
			continue
		}
		o := f.store.objects[*e.Target]
		if o.Attr.Kind == fsapi.Directory {
			dirs = append(dirs, k.name)
			empty := true
			for c, ce := range f.store.entries {
				empty = empty && (c.parent != o.Attr.Object || ce.Target == nil)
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
	target := func(name string) fsapi.ObjectID { return *f.store.entries[entryKey{f.config.Root, name}].Target }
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
		if f.store.objects[id].Attr.Nlink == 1 {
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
		if f.store.objects[target(from)].Attr.Kind == fsapi.Directory {
			same = emptyDirs
		}
		if len(same) > 1 && rng.IntN(3) == 0 {
			if pick := same[rng.IntN(len(same))]; pick != from {
				to = pick
				replaced := target(pick)
				if o := f.store.objects[replaced]; o.Attr.Kind == fsapi.Directory || o.Attr.Nlink == 1 {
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
			if p := f.store.pins[id]; p.Active {
				*pins = slices.Delete(*pins, i, i+1)
				return f.release(id), true
			}
		}
		return Operation{}, false
	default:
		for i, id := range *unlinked {
			o, ok := f.store.objects[id]
			if !ok || o.Attr.Nlink != 0 || len(o.References) != 0 {
				continue
			}
			busy := false
			for _, p := range f.store.pins {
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
	smallTime, largeTime   time.Duration
}

// applyWork builds catalogs of small and large other files and measures one
// Apply of kind there: bytes allocated (deterministic: a copy of the
// catalog shows at once) and the median time of 9 runs (a scan of the
// catalog shows only there).
func applyWork(t *testing.T, kind Kind, small, large int) opWork {
	t.Helper()
	var w opWork
	w.smallBytes, w.smallTime = applyWorkAt(t, kind, small)
	w.largeBytes, w.largeTime = applyWorkAt(t, kind, large)
	return w
}

func applyWorkAt(t *testing.T, kind Kind, others int) (uint64, time.Duration) {
	t.Helper()
	f := fixtureFor(t, "simulator")
	for i := range others {
		if err := f.store.Apply(t.Context(), f.create(fmt.Sprintf("o%05d", i), fsapi.Regular, objectID(uint64(10000+i)))); err != nil {
			t.Fatal(err)
		}
	}
	apply := func(op Operation) {
		if err := f.store.Apply(t.Context(), op); err != nil {
			t.Fatalf("kind %d: %v", op.Kind, err)
		}
	}
	next := uint64(500)
	apply(f.create("t", fsapi.Regular, objectID(next)))
	// prepare returns the measured operation after applying what it needs.
	prepare := func() Operation {
		next++
		switch kind {
		case Write:
			return f.write(objectID(500), int64(next%16), []byte("0123456789abcdef"))
		case Rmdir:
			apply(f.create("d", fsapi.Directory, objectID(next)))
			return f.unlink("d")
		case Rename:
			if _, ok := f.store.entries[entryKey{f.config.Root, "t"}]; ok && f.store.entries[entryKey{f.config.Root, "t"}].Target != nil {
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
	var bytes []uint64
	var times []time.Duration
	for range 9 {
		op := prepare()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		start := time.Now()
		apply(op)
		elapsed := time.Since(start)
		runtime.ReadMemStats(&after)
		bytes = append(bytes, after.TotalAlloc-before.TotalAlloc)
		times = append(times, elapsed)
	}
	slices.Sort(bytes)
	slices.Sort(times)
	return bytes[len(bytes)/2], times[len(times)/2]
}

// applyKnownFailures marks operation kinds whose Apply work grows with the
// catalog today, with the step that fixes them. The write row turned on
// with local apply (S4a A3). Rmdir and rename check emptiness by one seek
// since A3, but still count the parent's live names for its link count, and
// reclaim scans every pin and name: all three turn on with the index
// catalog (S4b: ent and pinobj range reads).
var applyKnownFailures = map[string]string{
	"rmdir":   "S4b: parent link count from an ent range read",
	"rename":  "S4b: parent link count from an ent range read",
	"reclaim": "S4b: pins and names by pinobj and ent range reads",
}

// reportWork applies the bound: allocated bytes within 2x+64 KiB (a copy
// of a 2048-file catalog is far above), time within 4x+50us. A marked row
// over the bound is skipped as a known failure; a marked row within it
// only logs (a timing cannot prove a bound).
func reportWork(t *testing.T, row string, w opWork) {
	t.Helper()
	t.Logf("%s: allocated %d -> %d bytes, median time %v -> %v", row, w.smallBytes, w.largeBytes, w.smallTime, w.largeTime)
	var over []string
	bytesOver := w.largeBytes > 2*w.smallBytes+64<<10
	if bytesOver {
		over = append(over, fmt.Sprintf("allocated %d -> %d bytes", w.smallBytes, w.largeBytes))
	}
	if w.largeTime > 4*w.smallTime+50*time.Microsecond {
		over = append(over, fmt.Sprintf("time %v -> %v", w.smallTime, w.largeTime))
	}
	task, marked := applyKnownFailures[row]
	switch {
	case len(over) > 0 && marked:
		t.Skipf("known failure (%s): work of one %s Apply grows with the catalog: %s", task, row, strings.Join(over, "; "))
	case len(over) > 0:
		t.Fatalf("work of one %s Apply grows with the catalog: %s", row, strings.Join(over, "; "))
	case marked:
		t.Logf("%s looks within its bound; remove its mark (%s) when the change that fixes it lands", row, task)
	}
}

// TestApplyWorkBoundedByCatalog: rows for rmdir, rename and reclaim, 16 vs
// 2048 other files. Known failures until S4b.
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

// TestNoCountLimitOnApplyOrLoad (S4a A3, plan P3, review m55-1 B1): count
// limits are admission rules only. With Limits of two pins, two objects,
// two names and two operations, many pins, files and released pins still
// apply, and Export, EncodeImage, DecodeImage, Open(image), Capture and
// Restore of that catalog all succeed: a replay, load, image or restore
// path never refuses on a count.
func TestNoCountLimitOnApplyOrLoad(t *testing.T) {
	f := fixtureFor(t, "simulator")
	f.config.Limits = Limits{Objects: 2, Entries: 2, Operations: 2, Pins: 2}
	f.store.config.Limits = f.config.Limits
	f.store.config.Limits.FileBytes = 16 << 20
	for i := range 6 {
		id := objectID(uint64(100 + i))
		f.apply(f.create(fmt.Sprintf("n%d", i), fsapi.Regular, id))
		f.apply(f.write(id, 0, []byte("counted at admission only")))
		for p := range 3 {
			pin := uuid(uint64(9000 + 10*i + p))
			f.apply(f.pin(id, pin))
			f.apply(f.release(pin))
		}
	}
	image, err := f.store.Export(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(image.Pins) != 18 || len(image.Objects) != 7 || len(image.Receipts) != 48 {
		t.Fatalf("catalog of %d pins, %d objects, %d receipts", len(image.Pins), len(image.Objects), len(image.Receipts))
	}
	raw, err := EncodeImage(image, f.config.Limits)
	if err != nil {
		t.Fatalf("encode over the count limits: %v", err)
	}
	if _, err = DecodeImage(raw, f.config.Limits); err != nil {
		t.Fatalf("decode over the count limits: %v", err)
	}
	snap, err := f.store.Capture(t.Context(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	f.reopen(image)
	g := &fixture{t: t, config: f.config}
	g.data, g.journal = freshSim(t), freshSim(t)
	if g.store, err = Restore(t.Context(), g.data, g.journal, f.config, snap, 1<<20); err != nil {
		t.Fatalf("restore over the count limits: %v", err)
	}
	if !bytes.Equal(g.read(objectID(105)), []byte("counted at admission only")) {
		t.Fatal("restored bytes differ")
	}
}
