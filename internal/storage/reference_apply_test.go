package storage

import (
	"bytes"
	"fmt"
	"math"
	"reflect"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// The full algorithm Apply ran before storage step S4a A3, kept verbatim as
// the independent oracle of TestApplyLocalMatchesFull: install into a whole
// copy of the catalog, check the primitive against the copy's pre-image
// and then the whole copy with validateCatalog. Only the names changed.

func (s *Store) referenceInstall(op Operation) error {
	seenObjects := map[fsapi.ObjectID]bool{}
	for _, c := range op.Objects {
		id := c.After.Attr.Object
		old, exists := s.objects[id]
		if seenObjects[id] || id.Home != s.config.Volume || !id.Valid() {
			return fmt.Errorf("%w: duplicate/foreign object edit", fsapi.Invalid)
		}
		seenObjects[id] = true
		if !exists {
			if c.Before != 0 || c.After.Attr.Revision != 1 || c.After.Descriptor.Creation != op.ID {
				return fsapi.Stale
			}
			if _, used := s.retired[id]; used {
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
		s.objects[id] = cloneObject(c.After)
	}
	seenEntries := map[entryKey]bool{}
	for _, c := range op.Entries {
		k := entryKey{c.After.Parent, c.After.Name}
		if seenEntries[k] || c.Before.Parent != k.parent || c.Before.Name != k.name || k.parent.Home != s.config.Volume || !validName(k.name) {
			return fsapi.Invalid
		}
		seenEntries[k] = true
		old, ok := s.entries[k]
		if !ok {
			old = Entry{Parent: k.parent, Name: k.name}
		}
		if !reflect.DeepEqual(old, c.Before) || old.Revision == math.MaxUint64 || c.After.Revision != old.Revision+1 {
			return fsapi.Stale
		}
		parent, exists := s.objects[k.parent]
		if !exists || parent.Attr.Kind != fsapi.Directory {
			return fsapi.NotDirectory
		}
		if _, changed := seenObjects[k.parent]; !changed {
			return fmt.Errorf("%w: entry edit lacks parent revision", fsapi.Invalid)
		}
		s.entries[k] = cloneEntry(c.After)
	}
	seenPins := map[fsapi.UUID]bool{}
	for _, c := range op.Pins {
		p := c.After
		old, exists := s.pins[p.ID]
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
		if _, exists := s.objects[p.Object]; !exists {
			return fsapi.NotFound
		}
		s.pins[p.ID] = p
	}
	if op.Kind == Reclaim {
		o, exists := s.objects[op.Object]
		if !exists || op.Object == s.config.Root {
			return fsapi.NotFound
		}
		if o.Attr.Revision != op.ExpectedRevision || o.LedgerRevision != op.ExpectedLedgerRevision {
			return fsapi.Stale
		}
		if o.Attr.Nlink != 0 || len(o.References) != 0 {
			return fsapi.Busy
		}
		for _, p := range s.pins {
			if p.Active && p.Object == op.Object {
				return fsapi.Busy
			}
		}
		for _, e := range s.entries {
			if e.Target != nil && (e.Parent == op.Object || *e.Target == op.Object) {
				return fsapi.Busy
			}
		}
		s.retired[op.Object] = o.Descriptor
		delete(s.objects, op.Object)
	}
	return nil
}

func (s *Store) referencePrimitive(before *Store, op Operation) error {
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
		o, ok := s.objects[op.Object]
		if !ok || creations != 1 || o.Attr.Kind != kind || o.Attr.Revision != 1 || o.Attr.Nlink == 0 || kind == fsapi.Regular && o.Attr.Size != 0 || len(op.Entries) != 1 || op.Entries[0].Before.Target != nil || op.Entries[0].After.Target == nil || *op.Entries[0].After.Target != op.Object {
			return fsapi.Invalid
		}
	case Write, Truncate:
		old, ok := before.objects[op.Object]
		o, exists := s.objects[op.Object]
		if !ok || !exists || old.Attr.Kind != fsapi.Regular || len(op.Objects) != 1 || len(op.Entries) != 0 {
			return fsapi.Invalid
		}
		if op.Kind == Write {
			if len(op.Data) == 0 || int64(len(op.Data)) > s.config.Limits.FileBytes || fsapi.ValidateRange(op.Offset, int64(len(op.Data))) != nil || op.Size != 0 {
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
		o, ok := s.objects[op.Object]
		if op.Object.Home == s.config.Volume && (!ok || o.Attr.Kind != fsapi.Regular) {
			return fsapi.Invalid
		}
		if len(op.Entries) == 0 && len(op.Participants) > 1 && op.Object.Home == s.config.Volume && len(op.Objects) > 0 {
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
			if op.Kind == Rmdir {
				for _, e := range before.entries {
					if e.Parent == op.Object && e.Target != nil {
						return fsapi.NotEmpty
					}
				}
			}
		}
		if len(op.Entries) == 0 && len(op.Participants) > 1 && op.Object.Home == s.config.Volume && len(op.Objects) > 0 {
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
					if old, ok := before.objects[*e.Before.Target]; ok && old.Attr.Kind == fsapi.Directory {
						for _, child := range before.entries {
							if child.Parent == old.Attr.Object && child.Target != nil {
								return fsapi.NotEmpty
							}
						}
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
