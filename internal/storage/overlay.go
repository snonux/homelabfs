package storage

import (
	"bytes"
	"fmt"
	"math"
	"reflect"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Local apply through a per-command overlay (storage step S4a, commit A3;
// docs/design/Storage-core-S4-plan.md 2.1, decision P13). One operation's
// catalog changes are installed into a small overlay, never into the
// catalog. Its pre-images are read from the unchanged catalog, its
// post-images from the catalog plus the overlay, and only the keys the
// overlay touches are checked. A refusal drops the overlay: the catalog and
// every derived structure stay as they were, with nothing to undo. On
// success the overlay is merged once. The work is bounded by the operation
// (and, for a directory it changes, by that directory's live names), not by
// the catalog. validateCatalog, the full check, stays for every wholesale
// load, for VerifyIndex callers and as the test oracle.

// overlay is the set of catalog keys one operation writes. gone lists
// objects the operation reclaims (removed from objects, added to retired).
type overlay struct {
	objects map[fsapi.ObjectID]Object
	gone    map[fsapi.ObjectID]bool
	entries map[entryKey]Entry
	pins    map[fsapi.UUID]Pin
	retired map[fsapi.ObjectID]Descriptor
}

// view reads the catalog plus one overlay: the overlay first, then the
// unchanged base catalog.
type view struct {
	base *Store
	ov   *overlay
}

// catalogReader is what the per-key catalog rules read: the whole catalog
// (Store) or a catalog plus an overlay (view).
type catalogReader interface {
	object(fsapi.ObjectID) (Object, bool)
	entry(entryKey) (Entry, bool)
	retiredAs(fsapi.ObjectID) (Descriptor, bool)
	// liveChildren calls fn for every live name whose parent is dir, in no
	// particular order, until fn returns false.
	liveChildren(dir fsapi.ObjectID, fn func(Entry) bool)
}

func (s *Store) object(id fsapi.ObjectID) (Object, bool) {
	o, ok := s.objects[id]
	return o, ok
}

func (s *Store) entry(k entryKey) (Entry, bool) {
	e, ok := s.entries[k]
	return e, ok
}

func (s *Store) retiredAs(id fsapi.ObjectID) (Descriptor, bool) {
	d, ok := s.retired[id]
	return d, ok
}

// liveChildren of the whole catalog scans every name: it serves the full
// check of a wholesale load, whose name order may not be built yet.
func (s *Store) liveChildren(dir fsapi.ObjectID, fn func(Entry) bool) {
	for _, e := range s.entries {
		if e.Parent == dir && e.Target != nil && !fn(e) {
			return
		}
	}
}

// indexedChildren calls fn for the live names of dir in the base catalog,
// by a seek in the running name order: logarithmic plus the names visited.
func (s *Store) indexedChildren(dir fsapi.ObjectID, fn func(entryKey, Entry) bool) {
	s.index.names.AscendGreaterOrEqual(entryKey{parent: dir}, func(k entryKey) bool {
		if k.parent != dir {
			return false
		}
		return fn(k, s.entries[k])
	})
}

func (v *view) object(id fsapi.ObjectID) (Object, bool) {
	if v.ov.gone[id] {
		return Object{}, false
	}
	if o, ok := v.ov.objects[id]; ok {
		return o, true
	}
	return v.base.object(id)
}

func (v *view) entry(k entryKey) (Entry, bool) {
	if e, ok := v.ov.entries[k]; ok {
		return e, true
	}
	return v.base.entry(k)
}

func (v *view) pin(id fsapi.UUID) (Pin, bool) {
	if p, ok := v.ov.pins[id]; ok {
		return p, true
	}
	p, ok := v.base.pins[id]
	return p, ok
}

func (v *view) retiredAs(id fsapi.ObjectID) (Descriptor, bool) {
	if d, ok := v.ov.retired[id]; ok {
		return d, true
	}
	return v.base.retiredAs(id)
}

func (v *view) liveChildren(dir fsapi.ObjectID, fn func(Entry) bool) {
	for k, e := range v.ov.entries {
		if k.parent == dir && e.Target != nil && !fn(e) {
			return
		}
	}
	v.base.indexedChildren(dir, func(k entryKey, e Entry) bool {
		if _, changed := v.ov.entries[k]; changed {
			return true
		}
		return fn(e)
	})
}

// stage installs op into a new overlay and checks it against the unchanged
// catalog plus the overlay. On any error the overlay is dropped and s is
// unchanged. Callers hold s.mu or own s alone.
func (s *Store) stage(op Operation) (*overlay, error) {
	v := &view{base: s, ov: &overlay{
		objects: map[fsapi.ObjectID]Object{}, gone: map[fsapi.ObjectID]bool{},
		entries: map[entryKey]Entry{}, pins: map[fsapi.UUID]Pin{}, retired: map[fsapi.ObjectID]Descriptor{},
	}}
	if err := v.install(op); err != nil {
		return nil, err
	}
	if err := v.validatePrimitive(op); err != nil {
		return nil, err
	}
	if err := v.validateTouched(); err != nil {
		return nil, err
	}
	return v.ov, nil
}

// merge installs a checked overlay into the catalog and moves the running
// totals, name order and operation IDs with it, for one new receipt.
func (s *Store) merge(ov *overlay, receipt Receipt) {
	t := &s.index.totals
	for id := range ov.gone {
		if o, ok := s.objects[id]; ok {
			t.Objects--
			t.Bytes = t.Bytes.Sub(o.Attr.Size)
			delete(s.objects, id)
			s.index.orphans.Delete(id)
		}
	}
	for id, o := range ov.objects {
		if old, ok := s.objects[id]; ok {
			t.Objects--
			t.Bytes = t.Bytes.Sub(old.Attr.Size)
		}
		t.Objects++
		t.Bytes = t.Bytes.Add(o.Attr.Size)
		s.objects[id] = o
		if s.orphaned(o) {
			s.index.orphans.ReplaceOrInsert(id)
		} else {
			s.index.orphans.Delete(id)
		}
	}
	for id, d := range ov.retired {
		if _, ok := s.retired[id]; !ok {
			t.Retired++
		}
		s.retired[id] = d
	}
	for k, e := range ov.entries {
		old, ok := s.entries[k]
		if !ok {
			t.Entries++
		}
		if ok && old.Target != nil {
			s.index.names.Delete(k)
		}
		if e.Target != nil {
			s.index.names.ReplaceOrInsert(k)
		}
		s.entries[k] = e
	}
	for id, p := range ov.pins {
		if _, ok := s.pins[id]; !ok {
			s.index.objectPins[p.Object] = append(s.index.objectPins[p.Object], id)
		}
		s.pins[id] = p
	}
	s.receipts[receipt.Sequence] = receipt
	s.index.opids[receipt.ID] = receipt.Sequence
	t.Receipts++
	if s.cat != nil {
		s.cat.mirror(s, ov, receipt)
	}
}

// install writes op's afterimages into the overlay, checking each against
// the current state (catalog plus what op already wrote), as the full
// algorithm did on its copy of the catalog.
func (v *view) install(op Operation) error {
	if err := v.installObjects(op); err != nil {
		return err
	}
	if err := v.installEntries(op); err != nil {
		return err
	}
	if err := v.installPins(op); err != nil {
		return err
	}
	if op.Kind == Reclaim {
		return v.installReclaim(op)
	}
	return nil
}

func (v *view) installObjects(op Operation) error {
	volume := v.base.config.Volume
	for _, c := range op.Objects {
		id := c.After.Attr.Object
		if _, seen := v.ov.objects[id]; seen || id.Home != volume || !id.Valid() {
			return fmt.Errorf("%w: duplicate/foreign object edit", fsapi.Invalid)
		}
		old, exists := v.base.objects[id]
		if !exists {
			if c.Before != 0 || c.After.Attr.Revision != 1 || c.After.Descriptor.Creation != op.ID {
				return fsapi.Stale
			}
			if _, used := v.base.retired[id]; used {
				return fsapi.Stale
			}
		} else if err := objectStep(old, c); err != nil {
			return err
		}
		v.ov.objects[id] = cloneObject(c.After)
	}
	return nil
}

// objectStep checks that c is the next revision of old.
func objectStep(old Object, c ObjectChange) error {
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
	return nil
}

func (v *view) installEntries(op Operation) error {
	volume := v.base.config.Volume
	for _, c := range op.Entries {
		k := entryKey{c.After.Parent, c.After.Name}
		if _, seen := v.ov.entries[k]; seen || c.Before.Parent != k.parent || c.Before.Name != k.name || k.parent.Home != volume || !validName(k.name) {
			return fsapi.Invalid
		}
		old, ok := v.base.entries[k]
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
		if _, changed := v.ov.objects[k.parent]; !changed {
			return fmt.Errorf("%w: entry edit lacks parent revision", fsapi.Invalid)
		}
		v.ov.entries[k] = cloneEntry(c.After)
	}
	return nil
}

func (v *view) installPins(op Operation) error {
	volume := v.base.config.Volume
	for _, c := range op.Pins {
		p := c.After
		if _, seen := v.ov.pins[p.ID]; seen || !p.ID.Valid() || !p.Object.Valid() || p.Object.Home != volume || !p.Generation.Valid() || !p.Incarnation.Valid() {
			return fsapi.Invalid
		}
		old, exists := v.base.pins[p.ID]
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
		v.ov.pins[p.ID] = p
	}
	return nil
}

// installReclaim retires op.Object. The scans of every pin and name are the
// work S4b replaces with seeks (pinobj, ent range).
func (v *view) installReclaim(op Operation) error {
	o, exists := v.object(op.Object)
	if !exists || op.Object == v.base.config.Root {
		return fsapi.NotFound
	}
	if o.Attr.Revision != op.ExpectedRevision || o.LedgerRevision != op.ExpectedLedgerRevision {
		return fsapi.Stale
	}
	if o.Attr.Nlink != 0 || len(o.References) != 0 {
		return fsapi.Busy
	}
	for id := range v.base.pins {
		if p, _ := v.pin(id); p.Active && p.Object == op.Object {
			return fsapi.Busy
		}
	}
	for _, p := range v.ov.pins {
		if p.Active && p.Object == op.Object {
			return fsapi.Busy
		}
	}
	busy := func(e Entry) bool { return e.Target != nil && (e.Parent == op.Object || *e.Target == op.Object) }
	for k := range v.base.entries {
		if e, _ := v.entry(k); busy(e) {
			return fsapi.Busy
		}
	}
	for _, e := range v.ov.entries {
		if busy(e) {
			return fsapi.Busy
		}
	}
	v.ov.retired[op.Object] = o.Descriptor
	delete(v.ov.objects, op.Object)
	v.ov.gone[op.Object] = true
	return nil
}

// validatePrimitive checks that op is exactly its kind: pre-images come from
// the unchanged catalog (v.base), post-images from the catalog plus overlay.
func (v *view) validatePrimitive(op Operation) error {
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
		return v.validateCreate(op, creations)
	case Write, Truncate:
		return v.validatePayload(op)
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
			return nil
		}
		if len(op.Entries) != 1 || op.Entries[0].Before.Target != nil || op.Entries[0].After.Target == nil || *op.Entries[0].After.Target != op.Object {
			return fsapi.Invalid
		}
	case Unlink, Rmdir:
		return v.validateRemove(op)
	case Rename:
		return v.validateRename(op)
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

func (v *view) validateCreate(op Operation, creations int) error {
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
	return nil
}

func (v *view) validatePayload(op Operation) error {
	old, ok := v.base.objects[op.Object]
	o, exists := v.object(op.Object)
	if !ok || !exists || old.Attr.Kind != fsapi.Regular || len(op.Objects) != 1 || len(op.Entries) != 0 {
		return fsapi.Invalid
	}
	if op.Kind == Write {
		if len(op.Data) == 0 || int64(len(op.Data)) > v.base.config.Limits.FileBytes || fsapi.ValidateRange(op.Offset, int64(len(op.Data))) != nil || op.Size != 0 {
			return fsapi.Invalid
		}
		if o.Attr.Size != max(old.Attr.Size, op.Offset+int64(len(op.Data))) {
			return fsapi.Invalid
		}
	} else if op.Offset != 0 || len(op.Data) != 0 || op.Size < 0 || o.Attr.Size != op.Size {
		return fsapi.Invalid
	}
	return nil
}

// hasLiveChild reports whether dir holds a live name in the base catalog.
func (s *Store) hasLiveChild(dir fsapi.ObjectID) bool {
	found := false
	s.indexedChildren(dir, func(entryKey, Entry) bool {
		found = true
		return false
	})
	return found
}

func (v *view) validateRemove(op Operation) error {
	if o, ok := v.base.objects[op.Object]; ok {
		if (op.Kind == Rmdir) != (o.Attr.Kind == fsapi.Directory) {
			return fsapi.Invalid
		}
		if op.Kind == Rmdir && v.base.hasLiveChild(op.Object) {
			return fsapi.NotEmpty
		}
	}
	if len(op.Entries) == 0 && len(op.Participants) > 1 && op.Object.Home == v.base.config.Volume && len(op.Objects) > 0 {
		return nil
	}
	if len(op.Entries) != 1 || op.Entries[0].Before.Target == nil || *op.Entries[0].Before.Target != op.Object || op.Entries[0].After.Target != nil {
		return fsapi.Invalid
	}
	return nil
}

func (v *view) validateRename(op Operation) error {
	before := v.base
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
		if e.After.Target == nil || *e.After.Target != op.Object {
			continue
		}
		added++
		if e.Before.Target == nil {
			continue
		}
		old, ok := before.objects[*e.Before.Target]
		if !ok {
			continue
		}
		if source, found := before.objects[op.Object]; found && (old.Attr.Kind == fsapi.Directory) != (source.Attr.Kind == fsapi.Directory) {
			return fsapi.Invalid
		}
		if old.Attr.Kind == fsapi.Directory && before.hasLiveChild(old.Attr.Object) {
			return fsapi.NotEmpty
		}
	}
	if len(op.Participants) > 1 && len(op.Entries) == 1 && removed+added == 1 {
		return nil
	}
	if removed != 1 || added != 1 {
		return fsapi.Invalid
	}
	return nil
}

// validateTouched runs the per-object and per-name rules of validateCatalog
// for the keys the overlay touches, on the catalog plus the overlay. A key
// whose rule can change is touched when: the overlay writes it; it is an
// object an overlay name pointed to or now points to, or a name's parent
// (its link count and ledger); or it is a name an overlay object's old or
// new references name (the ledger's other side). No count rule: counts are
// checked at admission only (decision P3).
func (v *view) validateTouched() error {
	b := v.base
	volume := b.config.Volume
	objects := map[fsapi.ObjectID]bool{}
	for id := range v.ov.objects {
		objects[id] = true
	}
	home := func(id *fsapi.ObjectID) {
		if id != nil && id.Home == volume {
			objects[*id] = true
		}
	}
	for k, e := range v.ov.entries {
		objects[k.parent] = true
		home(e.Target)
		if old, ok := b.entries[k]; ok {
			home(old.Target)
		}
	}
	names := map[entryKey]bool{}
	for k := range v.ov.entries {
		names[k] = true
	}
	for id := range objects {
		if old, ok := b.objects[id]; ok {
			for _, r := range old.References {
				names[entryKey{r.Parent, r.Name}] = true
			}
		}
		o, ok := v.object(id)
		if !ok {
			continue
		}
		for _, r := range o.References {
			names[entryKey{r.Parent, r.Name}] = true
		}
		if id == b.config.Root {
			if err := checkRoot(v, b.config); err != nil {
				return err
			}
		}
		if err := checkObject(v, b.config, id, o); err != nil {
			return err
		}
	}
	for k := range names {
		if e, ok := v.entry(k); ok {
			if err := checkEntry(v, b.config, e); err != nil {
				return err
			}
		}
	}
	for id, d := range v.ov.retired {
		if err := checkRetired(v, volume, id, d); err != nil {
			return err
		}
	}
	for _, p := range v.ov.pins {
		if err := checkPin(v, p); err != nil {
			return err
		}
	}
	return nil
}
