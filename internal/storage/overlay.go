package storage

import (
	"bytes"
	"fmt"
	"math"
	"reflect"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/workstats"
)

// Local apply through an overlay (storage step S4a, commit A3; plan
// docs/design/Storage-core-S4-plan.md 2.1, review m55-1 B2).
//
// An operation is installed into a small per-command overlay, never into
// the catalog. Reads during install and validation go overlay first, then
// the unchanged catalog. validatePrimitive reads its pre-images from the
// unchanged catalog and its post-images from catalog plus overlay.
// validateTouched applies the per-object and per-name rules of
// validateCatalog to the keys the overlay holds and the keys whose rules
// they can change. A refusal drops the overlay: the catalog and every
// derived structure stay as they were. On success the overlay is merged
// once. No count limit applies here: counts are checked at admission only
// (plan P3).
type overlay struct {
	base *Store
	// objects maps a changed object to its afterimage; nil means the
	// object was reclaimed (removed from the catalog).
	objects map[fsapi.ObjectID]*Object
	entries map[entryKey]Entry
	pins    map[fsapi.UUID]Pin
	retired map[fsapi.ObjectID]Descriptor
}

func newOverlay(base *Store) *overlay {
	return &overlay{base: base, objects: map[fsapi.ObjectID]*Object{}, entries: map[entryKey]Entry{}, pins: map[fsapi.UUID]Pin{}, retired: map[fsapi.ObjectID]Descriptor{}}
}

// object returns the object after the operation.
func (v *overlay) object(id fsapi.ObjectID) (Object, bool) {
	if o, ok := v.objects[id]; ok {
		if o == nil {
			return Object{}, false
		}
		return *o, true
	}
	o, ok := v.base.objects[id]
	return o, ok
}

func (v *overlay) entry(k entryKey) (Entry, bool) {
	if e, ok := v.entries[k]; ok {
		return e, true
	}
	e, ok := v.base.entries[k]
	return e, ok
}

func (v *overlay) pin(id fsapi.UUID) (Pin, bool) {
	if p, ok := v.pins[id]; ok {
		return p, true
	}
	p, ok := v.base.pins[id]
	return p, ok
}

func (v *overlay) retiredAs(id fsapi.ObjectID) (Descriptor, bool) {
	if d, ok := v.retired[id]; ok {
		return d, true
	}
	d, ok := v.base.retired[id]
	return d, ok
}

// eachPin visits every pin after the operation until fn returns false.
func (v *overlay) eachPin(fn func(Pin) bool) {
	for id, p := range v.base.pins {
		if _, changed := v.pins[id]; changed {
			continue
		}
		if !fn(p) {
			return
		}
	}
	for _, p := range v.pins {
		if !fn(p) {
			return
		}
	}
}

// eachEntry visits every name after the operation until fn returns false.
func (v *overlay) eachEntry(fn func(Entry) bool) {
	for k, e := range v.base.entries {
		if _, changed := v.entries[k]; changed {
			continue
		}
		if !fn(e) {
			return
		}
	}
	for _, e := range v.entries {
		if !fn(e) {
			return
		}
	}
}

// eachObject visits every object after the operation until fn returns false.
func (v *overlay) eachObject(fn func(Object) bool) {
	for id, o := range v.base.objects {
		if _, changed := v.objects[id]; changed {
			continue
		}
		if !fn(o) {
			return
		}
	}
	for _, o := range v.objects {
		if o != nil && !fn(*o) {
			return
		}
	}
}

// eachChild visits the live names of parent after the operation: the live
// names of the unchanged catalog by the name order (one seek, then the
// directory's own names), with the overlay's changed names in their place.
func (v *overlay) eachChild(parent fsapi.ObjectID, fn func(Entry) bool) {
	stop := false
	v.base.index.names.AscendGreaterOrEqual(entryKey{parent: parent}, func(k entryKey) bool {
		workstats.Visited(1)
		if k.parent != parent {
			return false
		}
		e, changed := v.entries[k]
		if !changed {
			e = v.base.entries[k]
		}
		if e.Target != nil && !fn(e) {
			stop = true
			return false
		}
		return true
	})
	if stop {
		return
	}
	for k, e := range v.entries {
		if k.parent != parent || e.Target == nil {
			continue
		}
		if old, ok := v.base.entries[k]; ok && old.Target != nil {
			continue // visited above in name order
		}
		if !fn(e) {
			return
		}
	}
}

// hasLiveName reports whether parent has a live name in the unchanged
// catalog: one seek in the name order.
func (s *Store) hasLiveName(parent fsapi.ObjectID) bool {
	found := false
	s.index.names.AscendGreaterOrEqual(entryKey{parent: parent}, func(k entryKey) bool {
		workstats.Visited(1)
		found = k.parent == parent
		return false
	})
	return found
}

// install writes op's afterimages into the overlay, checking each against
// the state before it (the catalog, or an earlier change of the same op).
func (v *overlay) install(op Operation) error {
	s := v.base
	seenObjects := map[fsapi.ObjectID]bool{}
	for _, c := range op.Objects {
		id := c.After.Attr.Object
		old, exists := v.object(id)
		if seenObjects[id] || id.Home != s.config.Volume || !id.Valid() {
			return fmt.Errorf("%w: duplicate/foreign object edit", fsapi.Invalid)
		}
		seenObjects[id] = true
		if !exists {
			if c.Before != 0 || c.After.Attr.Revision != 1 || c.After.Descriptor.Creation != op.ID {
				return fsapi.Stale
			}
			if _, used := v.retiredAs(id); used {
				return fsapi.Stale
			}
		} else {
			if c.Before != old.Attr.Revision || c.Before == math.MaxUint64 || c.After.Attr.Revision != c.Before+1 || c.After.Descriptor != old.Descriptor {
				return fsapi.Stale
			}
			if c.After.LedgerRevision != old.LedgerRevision {
				if old.LedgerRevision == math.MaxUint64 || c.After.LedgerRevision != old.LedgerRevision+1 {
					return fsapi.Stale
				}
			} else if !reflect.DeepEqual(c.After.References, old.References) || old.Attr.Kind != fsapi.Directory && c.After.Attr.Nlink != old.Attr.Nlink {
				return fsapi.Stale
			}
			if !reflect.DeepEqual(c.After.Parent, old.Parent) && (c.After.Parent == nil || old.Parent == nil || old.Parent.Revision == math.MaxUint64 || c.After.Parent.Revision != old.Parent.Revision+1) {
				return fsapi.Stale
			}
		}
		after := cloneObject(c.After)
		v.objects[id] = &after
	}
	seenEntries := map[entryKey]bool{}
	for _, c := range op.Entries {
		k := entryKey{c.After.Parent, c.After.Name}
		if seenEntries[k] || c.Before.Parent != k.parent || c.Before.Name != k.name || k.parent.Home != s.config.Volume || !validName(k.name) {
			return fsapi.Invalid
		}
		seenEntries[k] = true
		old, ok := v.entry(k)
		if !ok {
			old = Entry{Parent: k.parent, Name: k.name}
		}
		if !reflect.DeepEqual(old, c.Before) || old.Revision == math.MaxUint64 || c.After.Revision != old.Revision+1 {
			return fsapi.Stale
		}
		parent, exists := v.object(k.parent)
		if !exists || parent.Attr.Kind != fsapi.Directory {
			return fsapi.NotDirectory
		}
		if _, changed := seenObjects[k.parent]; !changed {
			return fmt.Errorf("%w: entry edit lacks parent revision", fsapi.Invalid)
		}
		v.entries[k] = cloneEntry(c.After)
	}
	seenPins := map[fsapi.UUID]bool{}
	for _, c := range op.Pins {
		p := c.After
		old, exists := v.pin(p.ID)
		if seenPins[p.ID] || !p.ID.Valid() || !p.Object.Valid() || p.Object.Home != s.config.Volume || !p.Generation.Valid() || !p.Incarnation.Valid() {
			return fsapi.Invalid
		}
		seenPins[p.ID] = true
		if c.Before == nil {
			if exists || !p.Active {
				return fsapi.Stale
			}
		} else if !exists || old != *c.Before || !old.Active || p.Active || p.ID != old.ID || p.Object != old.Object || p.Generation != old.Generation || p.Incarnation != old.Incarnation {
			return fsapi.Stale
		}
		if _, exists := v.object(p.Object); !exists {
			return fsapi.NotFound
		}
		v.pins[p.ID] = p
	}
	if op.Kind == Reclaim {
		o, exists := v.object(op.Object)
		if !exists || op.Object == s.config.Root {
			return fsapi.NotFound
		}
		if o.Attr.Revision != op.ExpectedRevision || o.LedgerRevision != op.ExpectedLedgerRevision {
			return fsapi.Stale
		}
		if o.Attr.Nlink != 0 || len(o.References) != 0 {
			return fsapi.Busy
		}
		// Work bound left to S4b (pinobj and ent range reads).
		busy := false
		v.eachPin(func(p Pin) bool {
			busy = p.Active && p.Object == op.Object
			return !busy
		})
		if !busy {
			v.eachEntry(func(e Entry) bool {
				busy = e.Target != nil && (e.Parent == op.Object || *e.Target == op.Object)
				return !busy
			})
		}
		if busy {
			return fsapi.Busy
		}
		v.retired[op.Object] = o.Descriptor
		v.objects[op.Object] = nil
	}
	return nil
}

// validatePrimitive checks that op is exactly its kind of primitive: pre-
// images from the unchanged catalog, post-images from catalog plus overlay.
func (v *overlay) validatePrimitive(op Operation) error {
	before := v.base
	if op.Kind != Reclaim && (op.ExpectedRevision != 0 || op.ExpectedLedgerRevision != 0) {
		return fsapi.Invalid
	}
	// Reject payload effects disguised as another operation.
	if op.Kind != Write && op.Kind != Truncate && (len(op.Data) != 0 || op.Offset != 0 || op.Size != 0) {
		return fsapi.Invalid
	}
	if op.Kind != HandlePin && op.Kind != HandleRelease && len(op.Pins) != 0 {
		return fsapi.Invalid
	}
	creations := 0
	for _, c := range op.Objects {
		id := c.After.Attr.Object
		old, exists := before.objects[id]
		if !exists {
			creations++
			if op.Kind != Create && op.Kind != Mkdir && op.Kind != Symlink {
				return fsapi.Invalid
			}
		}
		if exists && c.After.Attr.Size != old.Attr.Size && (op.Kind != Write && op.Kind != Truncate || id != op.Object) {
			return fsapi.Invalid
		}
		if exists && !bytes.Equal(c.After.Text, old.Text) {
			return fsapi.Invalid
		}
	}
	switch op.Kind {
	case Create, Mkdir, Symlink:
		kind := fsapi.Regular
		if op.Kind == Mkdir {
			kind = fsapi.Directory
		}
		if op.Kind == Symlink {
			kind = fsapi.Symlink
		}
		o, ok := v.object(op.Object)
		if !ok || creations != 1 || o.Attr.Kind != kind || o.Attr.Revision != 1 || o.Attr.Nlink == 0 || kind == fsapi.Regular && o.Attr.Size != 0 || len(op.Entries) != 1 || op.Entries[0].Before.Target != nil || op.Entries[0].After.Target == nil || *op.Entries[0].After.Target != op.Object {
			return fsapi.Invalid
		}
	case Write, Truncate:
		old, ok := before.objects[op.Object]
		o, exists := v.object(op.Object)
		if !ok || !exists || old.Attr.Kind != fsapi.Regular || len(op.Objects) != 1 || len(op.Entries) != 0 {
			return fsapi.Invalid
		}
		if op.Kind == Write {
			if len(op.Data) == 0 || int64(len(op.Data)) > before.config.Limits.FileBytes || fsapi.ValidateRange(op.Offset, int64(len(op.Data))) != nil || op.Size != 0 {
				return fsapi.Invalid
			}
			expected := max(old.Attr.Size, op.Offset+int64(len(op.Data)))
			if o.Attr.Size != expected {
				return fsapi.Invalid
			}
		} else if op.Offset != 0 || len(op.Data) != 0 || op.Size < 0 || o.Attr.Size != op.Size {
			return fsapi.Invalid
		}
	case Setattr:
		if len(op.Objects) != 1 || len(op.Entries) != 0 {
			return fsapi.Invalid
		}
		c := op.Objects[0]
		old, ok := before.objects[c.After.Attr.Object]
		if !ok || c.After.Attr.Object != op.Object || old.Attr.Nlink != c.After.Attr.Nlink || !reflect.DeepEqual(old.References, c.After.References) || !reflect.DeepEqual(old.Parent, c.After.Parent) {
			return fsapi.Invalid
		}
	case Link:
		o, ok := v.object(op.Object)
		if op.Object.Home == before.config.Volume && (!ok || o.Attr.Kind != fsapi.Regular) {
			return fsapi.Invalid
		}
		if len(op.Entries) == 0 && len(op.Participants) > 1 && op.Object.Home == before.config.Volume && len(op.Objects) > 0 {
			break
		}
		if len(op.Entries) != 1 || op.Entries[0].Before.Target != nil || op.Entries[0].After.Target == nil || *op.Entries[0].After.Target != op.Object {
			return fsapi.Invalid
		}
	case Unlink, Rmdir:
		if o, ok := before.objects[op.Object]; ok {
			if (op.Kind == Rmdir) != (o.Attr.Kind == fsapi.Directory) {
				return fsapi.Invalid
			}
			if op.Kind == Rmdir && before.hasLiveName(op.Object) {
				return fsapi.NotEmpty
			}
		}
		if len(op.Entries) == 0 && len(op.Participants) > 1 && op.Object.Home == before.config.Volume && len(op.Objects) > 0 {
			break
		}
		if len(op.Entries) != 1 || op.Entries[0].Before.Target == nil || *op.Entries[0].Before.Target != op.Object || op.Entries[0].After.Target != nil {
			return fsapi.Invalid
		}
	case Rename:
		if len(op.Entries) == 0 {
			if len(op.Objects) != 0 && len(op.Participants) < 2 {
				return fsapi.Invalid
			}
			return nil
		}
		if len(op.Entries) > 2 || len(op.Entries) != 2 && len(op.Participants) < 2 {
			return fsapi.Invalid
		}
		var removed, added int
		for _, e := range op.Entries {
			if e.Before.Target != nil && e.After.Target != nil && *e.Before.Target == op.Object && *e.After.Target == op.Object {
				return fmt.Errorf("%w: same-object rename must be a no-op", fsapi.Invalid)
			}
			if e.Before.Target != nil && *e.Before.Target == op.Object && e.After.Target == nil {
				removed++
			}
			if e.After.Target != nil && *e.After.Target == op.Object {
				added++
				if e.Before.Target != nil {
					if old, ok := before.objects[*e.Before.Target]; ok {
						if source, found := before.objects[op.Object]; found && (old.Attr.Kind == fsapi.Directory) != (source.Attr.Kind == fsapi.Directory) {
							return fsapi.Invalid
						}
					}
					if old, ok := before.objects[*e.Before.Target]; ok && old.Attr.Kind == fsapi.Directory && before.hasLiveName(old.Attr.Object) {
						return fsapi.NotEmpty
					}
				}
			}
		}
		if len(op.Participants) > 1 && len(op.Entries) == 1 && removed+added == 1 {
			break
		}
		if removed != 1 || added != 1 {
			return fsapi.Invalid
		}
	case HandlePin, HandleRelease:
		if len(op.Objects) != 0 || len(op.Entries) != 0 || len(op.Pins) != 1 || op.Pins[0].After.Object != op.Object || op.Pins[0].After.Active != (op.Kind == HandlePin) {
			return fsapi.Invalid
		}
	case Reclaim:
		if len(op.Objects) != 0 || len(op.Entries) != 0 || len(op.Pins) != 0 {
			return fsapi.Invalid
		}
	}
	return nil
}

// validateTouched applies the rules of validateCatalog to every key whose
// rule the overlay can change, on catalog plus overlay. The unchanged
// catalog satisfies validateCatalog (it was loaded through it or reached by
// earlier checked operations), so every rule of an untouched key that reads
// only untouched keys still holds. The keys checked:
//   - every changed or reclaimed object, every changed name, pin and
//     retired allocation;
//   - the old and new target of every changed name (their ledger must
//     still match the name) and its parent (link count, emptiness);
//   - the names a changed object's ledger listed before (each must still
//     be in its ledger, or no longer point at it).
//
// No count rule (plan P3).
func (v *overlay) validateTouched() error {
	s := v.base
	volume, rootID := s.config.Volume, s.config.Root
	check := map[fsapi.ObjectID]bool{}
	for id := range v.objects {
		check[id] = true
	}
	for k, e := range v.entries {
		check[k.parent] = true
		if e.Target != nil && e.Target.Home == volume {
			check[*e.Target] = true
		}
		if old, ok := s.entries[k]; ok && old.Target != nil && old.Target.Home == volume {
			check[*old.Target] = true
		}
	}
	if check[rootID] {
		root, ok := v.object(rootID)
		if !ok || root.Attr.Kind != fsapi.Directory || root.Parent == nil || root.Parent.Object != rootID || root.Parent.EntryRevision != 0 || len(root.References) != 0 || root.Attr.Nlink < 2 {
			return fsapi.Invalid
		}
	}
	for id := range check {
		o, ok := v.object(id)
		if !ok {
			// Reclaimed: install refused a reclaim while a live name or an
			// active pin used it; no live name may point at it.
			if old, was := s.objects[id]; was {
				for _, r := range old.References {
					if e, found := v.entry(entryKey{r.Parent, r.Name}); found && e.Target != nil && *e.Target == id {
						return fsapi.Invalid
					}
				}
			}
			continue
		}
		if err := v.validateObjectAt(id, o); err != nil {
			return err
		}
		if _, retired := v.retiredAs(id); retired {
			return fsapi.Invalid
		}
		// Names that pointed at the object before must still be in its
		// ledger while they point at it.
		if old, was := s.objects[id]; was {
			for _, r := range old.References {
				if r.Parent.Home != volume {
					continue
				}
				e, found := v.entry(entryKey{r.Parent, r.Name})
				if found && e.Target != nil && *e.Target == id && !slices.Contains(o.References, Reference{e.Parent, e.Name, e.Revision}) {
					return fmt.Errorf("%w: entry lacks home reference", fsapi.Invalid)
				}
			}
		}
	}
	for _, e := range v.entries {
		if err := v.validateEntryAt(e); err != nil {
			return err
		}
	}
	for id, d := range v.retired {
		if !id.Valid() || id.Home != volume || d.Object != id || !d.Creation.Valid() || d.Kind < fsapi.Regular || d.Kind > fsapi.Symlink {
			return fsapi.Invalid
		}
		if _, ok := v.object(id); ok {
			return fsapi.Invalid
		}
	}
	for _, p := range v.pins {
		if !p.ID.Valid() || !p.Object.Valid() || !p.Generation.Valid() || !p.Incarnation.Valid() {
			return fsapi.Invalid
		}
		if p.Active {
			if _, ok := v.object(p.Object); !ok {
				return fsapi.Invalid
			}
		}
	}
	return nil
}

// validateObjectAt is validateCatalog's rule for one object, on catalog
// plus overlay.
func (v *overlay) validateObjectAt(id fsapi.ObjectID, o Object) error {
	volume, rootID := v.base.config.Volume, v.base.config.Root
	if err := validateObject(o, volume); err != nil {
		return err
	}
	if id != o.Attr.Object {
		return fsapi.Invalid
	}
	if o.Attr.Kind != fsapi.Directory {
		if o.Attr.Nlink != uint64(len(o.References)) {
			return fmt.Errorf("%w: home link ledger", fsapi.Invalid)
		}
	} else if id != rootID && len(o.References) > 1 {
		return fsapi.Invalid
	}
	for _, r := range o.References {
		if r.Parent.Home == volume {
			e, ok := v.entry(entryKey{r.Parent, r.Name})
			if !ok || e.Target == nil || *e.Target != id || e.Revision != r.Revision {
				return fmt.Errorf("%w: ledger lacks exact entry", fsapi.Invalid)
			}
		}
	}
	if o.Attr.Kind != fsapi.Directory {
		return nil
	}
	if id != rootID {
		if len(o.References) == 0 {
			if o.Attr.Nlink != 0 {
				return fsapi.Invalid
			}
		} else {
			r := o.References[0]
			if o.Parent.Object != r.Parent || o.Parent.EntryRevision != r.Revision {
				return fsapi.Invalid
			}
		}
	}
	// Link count and emptiness: the directory's own live names (work
	// bounded by its size, not the catalog's; a seek per name is S4b).
	expected, foreign, live := uint64(2), false, false
	v.eachChild(id, func(e Entry) bool {
		live = true
		if e.Target.Home != volume {
			foreign = true
		}
		if child, ok := v.object(*e.Target); ok && child.Attr.Kind == fsapi.Directory {
			expected++
		}
		return true
	})
	if live && o.Attr.Nlink == 0 {
		return fmt.Errorf("%w: removed directory has live children", fsapi.Invalid)
	}
	if o.Attr.Nlink != 0 && o.Attr.Nlink != expected && !foreign {
		return fmt.Errorf("%w: directory link accounting", fsapi.Invalid)
	}
	visited := map[fsapi.ObjectID]bool{}
	cur := id
	for cur != rootID {
		if visited[cur] {
			return fmt.Errorf("%w: directory ancestry cycle", fsapi.Invalid)
		}
		visited[cur] = true
		p, exists := v.object(cur)
		if !exists || p.Parent == nil {
			break
		}
		cur = p.Parent.Object
		if cur.Home != volume {
			break
		}
	}
	return nil
}

// validateEntryAt is validateCatalog's rule for one name, on catalog plus
// overlay.
func (v *overlay) validateEntryAt(e Entry) error {
	volume := v.base.config.Volume
	if !validName(e.Name) || e.Revision == 0 {
		return fsapi.Invalid
	}
	if parent, ok := v.object(e.Parent); !ok || parent.Attr.Kind != fsapi.Directory {
		// A reclaimed directory keeps its exact name tombstones (see
		// validateCatalog).
		d, retired := v.retiredAs(e.Parent)
		if e.Target != nil || !retired || d.Kind != fsapi.Directory {
			if !ok {
				return fsapi.NotFound
			}
			return fsapi.NotDirectory
		}
	}
	if e.Target == nil {
		return nil
	}
	if !e.Target.Valid() {
		return fsapi.Invalid
	}
	if e.Target.Home == volume {
		o, ok := v.object(*e.Target)
		if !ok {
			return fsapi.Invalid
		}
		if !slices.Contains(o.References, Reference{e.Parent, e.Name, e.Revision}) {
			return fmt.Errorf("%w: entry lacks home reference", fsapi.Invalid)
		}
	}
	return nil
}

// merge installs the overlay into the catalog. The caller has advanced the
// derived index from the catalog to the overlay first.
func (s *Store) merge(v *overlay) {
	for id, o := range v.objects {
		if o == nil {
			delete(s.objects, id)
		} else {
			s.objects[id] = *o
		}
	}
	for k, e := range v.entries {
		s.entries[k] = e
	}
	for id, p := range v.pins {
		s.pins[id] = p
	}
	for id, d := range v.retired {
		s.retired[id] = d
	}
}
