package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"slices"
	"sort"
	"time"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/index"
	"git.buetow.org/homelabfs/internal/workstats"
)

// Apply installs one trusted committed primitive. Duplicate slots must contain
// identical semantic bytes and return without touching payloads or newer names.
// A gap, stale revision or conflicting duplicate cannot advance the catalog.
func (s *Store) Apply(ctx context.Context, op Operation) error {
	return s.apply(ctx, op, nil)
}

// ApplyAt is Apply for an operation applied from the journal frame that
// mark names (storage step S5, A2): the mark is recorded with the
// operation's changes, before a cut can close the layer, so the next
// checkpoint record names exactly the journal position its catalog
// holds. A duplicate slot records nothing.
func (s *Store) ApplyAt(ctx context.Context, op Operation, mark index.Mark) error {
	return s.apply(ctx, op, &mark)
}

// Note records the journal mark of a selected frame that changes nothing
// in the store (genesis, a duplicate effect): the next cut carries it.
func (s *Store) Note(mark index.Mark) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cat != nil {
		s.cat.mark = mark
	}
}

// NoteSeal records a journal SEAL the history passed before its next
// applied frame (S6): the mark of the SEAL frame, with the chain digest at
// it, the selected-prefix digest and the slot count before it. Older or
// equal SEALs are ignored.
func (s *Store) NoteSeal(mark index.Mark) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cat != nil && MarkSequence(mark) > MarkSequence(s.cat.seal) {
		s.cat.seal = mark
	}
}

func (s *Store) apply(ctx context.Context, op Operation, mark *index.Mark) error {
	op = cloneOperation(op)
	raw, err := operationBytes(op)
	if err != nil {
		return err
	}
	digest := sha256.Sum256(raw)
	workstats.Encoded(len(raw))
	workstats.Hashed(len(raw))
	if err = s.waitLayer(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	if r, ok, e := s.cat.receipt(op.Position.Sequence); ok || e != nil {
		s.mu.Unlock()
		return duplicate(r, op, digest, e)
	}
	s.mu.Unlock()
	homes, err := s.operationHomes(op)
	if err != nil {
		return err
	}
	if len(homes) > 1 {
		if s.config.Closure == nil {
			return fmt.Errorf("%w: foreign-home operation needs coordinated closure", fsapi.Unavailable)
		}
		release, e := s.config.Closure.Enter(ctx, op, homes)
		if e != nil {
			return e
		}
		if release == nil {
			return fmt.Errorf("%w: missing closure gate", fsapi.Unavailable)
		}
		defer release()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err = ctx.Err(); err != nil {
		return err
	}
	if !s.ready {
		return fsapi.Unavailable
	}
	if s.checkpoint.Valid() {
		return fsapi.Busy
	}
	if err = s.checkSealed(); err != nil {
		return err
	}
	if !op.ID.Valid() || !op.Object.Valid() || !validPosition(op.Position, s.config.Volume) || !sameHistory(op.Position, s.position) || op.Position.Sequence == 0 || op.Kind < Create || op.Kind > Reclaim {
		return fmt.Errorf("%w: operation identity/history", fsapi.Invalid)
	}
	if r, ok, e := s.cat.receipt(op.Position.Sequence); ok || e != nil {
		return duplicate(r, op, digest, e)
	}
	if _, used, e := s.cat.operationSlot(op.ID); used || e != nil {
		return firstErr(e, fmt.Errorf("%w: operation identity reused", fsapi.Stale))
	}
	if s.position.Sequence == math.MaxUint64 || op.Position.Sequence != s.position.Sequence+1 {
		return fmt.Errorf("%w: noncontiguous operation", fsapi.Stale)
	}
	// Local apply (S4a A3): the overlay is checked against the unchanged
	// catalog; a refusal leaves no trace. No count limit here: counts are
	// admission's (decision P3), so a replay never refuses on one.
	ov, err := s.stage(op)
	if err != nil {
		return err
	}
	_ = s.point(ctx, failpoint.StorageOverlayBuilt)
	for _, change := range op.Objects {
		if change.Before == 0 {
			if err = s.checkReservation(ctx, change.After.Descriptor); err != nil {
				return err
			}
		}
	}
	// Close serving before the first fallible physical mutation. A failed
	// apply leaves the catalog unmerged and all evidence intact, requiring
	// clean recovery. The payload steps read the pre-image (old size, the
	// reclaimed object), so the overlay is merged after them.
	s.ready = false
	for _, change := range op.Objects {
		if change.Before == 0 {
			if err = s.ensureObject(ctx, change.After.Descriptor, true); err != nil {
				return err
			}
			s.noteCut(change.After.Descriptor.Object, 0) // cut_i: a Create cuts to 0
		}
	}
	if op.Kind == Write || op.Kind == Truncate {
		if mark != nil {
			s.rd.at = MarkSequence(*mark)
		}
		if err = s.applyPayload(ctx, op); err != nil {
			return err
		}
		s.cat.current.payload(op.Object)
	}
	if op.Kind == Reclaim {
		if err = s.removePayload(ctx, op.Object); err != nil {
			return err
		}
		s.noteCut(op.Object, 0) // cut_i: a Reclaim cuts to 0
	}
	s.merge(ov, Receipt{op.Position.Sequence, op.ID, digest})
	_ = s.point(ctx, failpoint.StorageApplyMerged)
	if err = s.catalogErr(); err != nil {
		return err // the store stays closed: a rebuild serves again
	}
	s.position = op.Position
	if mark != nil {
		s.cat.mark = *mark
	}
	s.ready = true
	s.lastApply.Store(time.Now().UnixNano())
	s.maybeCut()
	return nil
}

// duplicate answers an operation whose slot already has a receipt: the
// same bytes are a no-op, other bytes a conflict.
func duplicate(r Receipt, op Operation, digest [32]byte, err error) error {
	if err != nil {
		return err
	}
	if r.ID == op.ID && r.SHA256 == digest {
		return nil
	}
	return fmt.Errorf("%w: conflicting duplicate", fsapi.Stale)
}

// Stat returns committed metadata for an exact ID, including unlinked objects.
func (s *Store) Stat(ctx context.Context, id fsapi.ObjectID) (Object, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.readable(ctx); err != nil {
		return Object{}, err
	}
	o, ok, err := s.cat.object(id)
	if err != nil {
		return Object{}, err
	}
	if !ok {
		return Object{}, fsapi.NotFound
	}
	return o, nil
}

// Allocated reports whether the catalog holds id, as an object or as the
// retired descriptor of a reclaimed one. Retired descriptors are never
// compacted (Storage-core.md 11), so an identity once applied stays known
// here also after its journal frames were trimmed (task vb5).
func (s *Store) Allocated(ctx context.Context, id fsapi.ObjectID) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.readable(ctx); err != nil {
		return false, err
	}
	_, live, err := s.cat.object(id)
	if err != nil || live {
		return live, err
	}
	_, retired, err := s.cat.retiredAs(id)
	return retired, err
}

// Lookup resolves one raw logical name without consulting host directory names.
// Foreign target IDs are returned for the service to route to their home.
func (s *Store) Lookup(ctx context.Context, parent fsapi.ObjectID, name string) (Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.readable(ctx); err != nil {
		return Entry{}, err
	}
	if !validName(name) {
		return Entry{}, fsapi.Invalid
	}
	if err := s.directory(parent); err != nil {
		return Entry{}, err
	}
	e, ok, err := s.cat.entry(entryKey{parent, name})
	if err != nil {
		return Entry{}, err
	}
	if !ok || e.Target == nil {
		return Entry{}, fsapi.NotFound
	}
	return e, nil
}

// ReadDir returns a bounded, sorted raw-name page after the exclusive name cursor.
// Tombstones and synthesized dot entries are not returned. The service binds a
// traversal to its directory revision and visibility generation.
func (s *Store) ReadDir(ctx context.Context, parent fsapi.ObjectID, after string, limit int) ([]Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.readable(ctx); err != nil {
		return nil, err
	}
	if limit < 1 || limit > 1024 {
		return nil, fsapi.Invalid
	}
	if err := s.directory(parent); err != nil {
		return nil, err
	}
	// ent holds live names only, sorted by raw bytes within a parent: one
	// seek, then at most limit names (task 7z4; S4b).
	out := make([]Entry, 0)
	err := s.cat.names(parent, after, limit, func(e Entry) bool {
		workstats.Visited(1)
		out = append(out, e)
		return true
	})
	if err != nil {
		s.ready = false
		return nil, err
	}
	return out, nil
}

// Read reads a committed logical range by immutable home ID. Reads never change
// atime. Unlinked payloads stay readable until explicitly protected reclamation.
func (s *Store) Read(ctx context.Context, id fsapi.ObjectID, p []byte, offset int64) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.readable(ctx); err != nil {
		return 0, err
	}
	if err := fsapi.ValidateRange(offset, int64(len(p))); err != nil {
		return 0, err
	}
	o, ok, err := s.cat.object(id)
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, fsapi.NotFound
	}
	if o.Attr.Kind != fsapi.Regular {
		return 0, fsapi.Invalid
	}
	if len(p) == 0 {
		return 0, nil
	}
	if offset >= o.Attr.Size {
		return 0, io.EOF
	}
	amount := int64(len(p))
	short := amount > o.Attr.Size-offset
	if short {
		amount = o.Attr.Size - offset
	}
	if err := s.checkPrivate(ctx, objectPath(id)+"/payload", false); err != nil {
		return 0, err
	}
	f, err := s.data.Open(ctx, objectPath(id)+"/payload", os.O_RDONLY, 0)
	if err != nil {
		return 0, err
	}
	defer func() { _ = f.Close() }()
	// Verify on read (S3): every block the range touches is checked against
	// its checksum; a mismatch returns no bytes.
	if err = s.readVerified(ctx, f, id, p[:amount], offset, o.Attr.Size); err != nil {
		return 0, err
	}
	if short {
		return int(amount), io.EOF
	}
	return int(amount), nil
}

// validateCatalog is the full structural check of a catalog: every rule for
// every key, read through the layers. It checks no count: counts are
// admission's (decision P3), so a load, restore or encode never refuses on
// one. Structural decode bounds stay with the decoders.
func (s *Store) validateCatalog() error {
	if err := checkRoot(s, s.config); err != nil {
		return err
	}
	err := s.eachObject(func(o Object) error { return checkObject(s, s.config, o.Attr.Object, o) })
	if err == nil {
		err = s.eachEntry(func(e Entry) error { return checkEntry(s, s.config, e) })
	}
	if err == nil {
		err = layeredSource{s.cat}.each(index.Retired, func(_, v []byte) error {
			d, e := index.DecodeDescriptor(v)
			return firstErr(e, checkRetired(s, s.config.Volume, d.Object, Descriptor(d)))
		})
	}
	if err == nil {
		err = s.eachPin(func(p Pin) error { return checkPin(s, p) })
	}
	return firstErr(err, s.catalogErr())
}

// eachObject calls fn for every object in ID order until it fails.
func (s *Store) eachObject(fn func(Object) error) error {
	return layeredSource{s.cat}.each(index.Objects, func(_, v []byte) error {
		r, err := index.DecodeObject(v)
		if err != nil {
			return err
		}
		return fn(fromRecord(r))
	})
}

// eachEntry calls fn for every name, live then removed, until it fails.
func (s *Store) eachEntry(fn func(Entry) error) error {
	for _, b := range []string{index.Entries, index.Tombs} {
		err := layeredSource{s.cat}.each(b, func(k, v []byte) error {
			e, err := s.decodeName(b, k, v)
			if err != nil {
				return err
			}
			return fn(e)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// decodeName decodes one record of ent (live) or tomb (removed).
func (s *Store) decodeName(bucket string, k, v []byte) (Entry, error) {
	parent, name, err := index.ParseNameKey(k)
	if err != nil {
		return Entry{}, err
	}
	e := Entry{Parent: fsapi.ObjectID{Home: s.config.Volume, Allocation: parent}, Name: name}
	if bucket == index.Tombs {
		e.Revision, err = index.DecodeRevision(v)
		return e, err
	}
	r, err := index.DecodeEntry(v)
	e.Revision, e.Target = r.Revision, &r.Target
	return e, err
}

// eachPin calls fn for every pin in ID order until it fails.
func (s *Store) eachPin(fn func(Pin) error) error {
	return layeredSource{s.cat}.each(index.Pins, func(k, v []byte) error {
		id, err := index.ParseUUIDKey(k)
		r, e := index.DecodePin(v)
		if err = firstErr(err, e); err != nil {
			return err
		}
		return fn(Pin{ID: id, Object: r.Object, Generation: r.Generation, Incarnation: r.Incarnation, Active: r.Active})
	})
}

// eachReceipt calls fn for every receipt in slot order until it fails.
func (s *Store) eachReceipt(fn func(Receipt) error) error {
	return layeredSource{s.cat}.each(index.Receipts, func(k, v []byte) error {
		slot, err := index.ParseSlot(k)
		r, e := index.DecodeReceipt(v)
		if err = firstErr(err, e); err != nil {
			return err
		}
		return fn(Receipt{Sequence: slot, ID: r.ID, SHA256: r.SHA256})
	})
}

func checkRoot(r catalogReader, c Config) error {
	root, ok := r.object(c.Root)
	if !ok || root.Attr.Kind != fsapi.Directory || root.Parent == nil || root.Parent.Object != c.Root || root.Parent.EntryRevision != 0 || len(root.References) != 0 || root.Attr.Nlink < 2 {
		return fsapi.Invalid
	}
	return nil
}

// checkObject runs the rules of one object: its own fields, its link
// ledger against the names, and for a directory its link count, children
// and ancestry.
func checkObject(r catalogReader, c Config, id fsapi.ObjectID, o Object) error {
	if err := validateObject(o, c.Volume); err != nil {
		return err
	}
	if id != o.Attr.Object {
		return fsapi.Invalid
	}
	if o.Attr.Kind != fsapi.Directory {
		if o.Attr.Nlink != uint64(len(o.References)) {
			return fmt.Errorf("%w: home link ledger", fsapi.Invalid)
		}
	} else if id != c.Root && len(o.References) > 1 {
		return fsapi.Invalid
	}
	for _, ref := range o.References {
		if ref.Parent.Home == c.Volume {
			e, ok := r.entry(entryKey{ref.Parent, ref.Name})
			if !ok || e.Target == nil || *e.Target != id || e.Revision != ref.Revision {
				return fmt.Errorf("%w: ledger lacks exact entry", fsapi.Invalid)
			}
		}
	}
	if o.Attr.Kind != fsapi.Directory {
		return nil
	}
	return checkDirectory(r, c, id, o)
}

func checkDirectory(r catalogReader, c Config, id fsapi.ObjectID, o Object) error {
	if id != c.Root {
		if len(o.References) == 0 {
			if o.Attr.Nlink != 0 {
				return fsapi.Invalid
			}
		} else {
			ref := o.References[0]
			if o.Parent.Object != ref.Parent || o.Parent.EntryRevision != ref.Revision {
				return fsapi.Invalid
			}
		}
	}
	if v, ok := r.(*view); !ok || !v.linksHold(id, o) {
		if err := checkLinks(r, c, id, o); err != nil {
			return err
		}
	}
	visited := map[fsapi.ObjectID]bool{}
	cur := id
	for cur != c.Root {
		if visited[cur] {
			return fmt.Errorf("%w: directory ancestry cycle", fsapi.Invalid)
		}
		visited[cur] = true
		v, exists := r.object(cur)
		if !exists || v.Parent == nil {
			break
		}
		cur = v.Parent.Object
		if cur.Home != c.Volume {
			break
		}
	}
	return nil
}

// checkLinks is the full link rule of a directory: a removed directory has
// no live name, and a live one without foreign names has two links plus
// one per subdirectory. It visits the directory's names.
func checkLinks(r catalogReader, c Config, id fsapi.ObjectID, o Object) error {
	expected := uint64(2)
	foreign := false
	var err error
	r.liveChildren(id, func(e Entry) bool {
		if o.Attr.Nlink == 0 {
			err = fmt.Errorf("%w: removed directory has live children", fsapi.Invalid)
			return false
		}
		foreign = foreign || e.Target.Home != c.Volume
		if child, ok := r.object(*e.Target); ok && child.Attr.Kind == fsapi.Directory {
			expected++
		}
		return true
	})
	if err != nil {
		return err
	}
	if o.Attr.Nlink != 0 && o.Attr.Nlink != expected && !foreign {
		return fmt.Errorf("%w: directory link accounting", fsapi.Invalid)
	}
	return nil
}

// checkEntry runs the rules of one name: its own fields, its parent, and
// the ledger of its home target.
func checkEntry(r catalogReader, c Config, e Entry) error {
	if !validName(e.Name) || e.Revision == 0 {
		return fsapi.Invalid
	}
	if err := isDirectory(r, e.Parent); err != nil {
		// Reclaimed directories retain their exact name tombstones. Their
		// permanent descriptor proves parent identity/type without keeping
		// an otherwise dead directory live. Live entries still need a live
		// directory and cannot be legitimized by allocation evidence.
		d, retired := r.retiredAs(e.Parent)
		if e.Target != nil || !retired || d.Kind != fsapi.Directory {
			return err
		}
	}
	if e.Target == nil {
		return nil
	}
	if !e.Target.Valid() {
		return fsapi.Invalid
	}
	if e.Target.Home == c.Volume {
		o, ok := r.object(*e.Target)
		if !ok {
			return fsapi.Invalid
		}
		if !slices.Contains(o.References, Reference{e.Parent, e.Name, e.Revision}) {
			return fmt.Errorf("%w: entry lacks home reference", fsapi.Invalid)
		}
	}
	return nil
}

func checkRetired(r catalogReader, volume fsapi.UUID, id fsapi.ObjectID, d Descriptor) error {
	if !id.Valid() || id.Home != volume || d.Object != id || !d.Creation.Valid() || d.Kind < fsapi.Regular || d.Kind > fsapi.Symlink {
		return fsapi.Invalid
	}
	if _, ok := r.object(id); ok {
		return fsapi.Invalid
	}
	return nil
}

func checkPin(r catalogReader, p Pin) error {
	if !p.ID.Valid() || !p.Object.Valid() || !p.Generation.Valid() || !p.Incarnation.Valid() {
		return fsapi.Invalid
	}
	if p.Active {
		if _, ok := r.object(p.Object); !ok {
			return fsapi.Invalid
		}
	}
	return nil
}

func isDirectory(r catalogReader, id fsapi.ObjectID) error {
	o, ok := r.object(id)
	if !ok {
		return fsapi.NotFound
	}
	if o.Attr.Kind != fsapi.Directory {
		return fsapi.NotDirectory
	}
	return nil
}

func validateObject(o Object, volume fsapi.UUID) error {
	a := o.Attr
	d := o.Descriptor
	if a.Validate() != nil || a.Object.Home != volume || d.Object != a.Object || d.Kind != a.Kind || !d.Creation.Valid() || o.LedgerRevision == 0 {
		return fsapi.Invalid
	}
	if a.Kind != fsapi.Symlink && len(o.Text) != 0 || a.Kind == fsapi.Symlink && (len(o.Text) == 0 || len(o.Text) > 4096 || int64(len(o.Text)) != a.Size || bytes.IndexByte(o.Text, 0) >= 0) {
		return fsapi.Invalid
	}
	if a.Kind == fsapi.Directory {
		if o.Parent == nil || !o.Parent.Object.Valid() || o.Parent.Revision == 0 || a.Size != 0 {
			return fsapi.Invalid
		}
	} else if o.Parent != nil {
		return fsapi.Invalid
	}
	for i, r := range o.References {
		if !r.Parent.Valid() || !validName(r.Name) || r.Revision == 0 {
			return fsapi.Invalid
		}
		if i > 0 && compareRef(o.References[i-1], r) >= 0 {
			return fsapi.Invalid
		}
	}
	return nil
}

func (s *Store) operationHomes(op Operation) ([]fsapi.UUID, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	homes := map[fsapi.UUID]bool{s.config.Volume: true}
	add := func(id fsapi.ObjectID) {
		if id.Valid() {
			homes[id.Home] = true
		}
	}
	for _, change := range op.Objects {
		if old, ok := s.object(change.After.Attr.Object); ok {
			for _, r := range old.References {
				add(r.Parent)
			}
			if old.Parent != nil {
				add(old.Parent.Object)
			}
		}
	}
	add(op.Object)
	for _, o := range op.Objects {
		add(o.After.Attr.Object)
		for _, r := range o.After.References {
			add(r.Parent)
		}
		if o.After.Parent != nil {
			add(o.After.Parent.Object)
		}
	}
	for _, e := range op.Entries {
		add(e.After.Parent)
		if e.Before.Target != nil {
			add(*e.Before.Target)
		}
		if e.After.Target != nil {
			add(*e.After.Target)
		}
	}
	result := make([]fsapi.UUID, 0, len(homes))
	for h := range homes {
		result = append(result, h)
	}
	sort.Slice(result, func(i, j int) bool { return bytes.Compare(result[i][:], result[j][:]) < 0 })
	if len(op.Participants) != len(result) || !slices.Equal(op.Participants, result) {
		return nil, fmt.Errorf("%w: exact sorted participant set", fsapi.Invalid)
	}
	return result, nil
}
func (s *Store) removePayload(ctx context.Context, id fsapi.ObjectID) error {
	o, _ := s.object(id)
	if o.Attr.Kind != fsapi.Regular {
		return nil
	}
	err := s.checkPrivate(ctx, objectPath(id)+"/payload", false)
	if s.redo && errors.Is(err, fs.ErrNotExist) {
		// The redo of a reused store's suffix (S5 R7) reaches a Reclaim
		// its killed run already applied: the payload unlink is not
		// covered by the record. The overlay checked the reclaim against
		// the record; only the unlink is already done (S6, found by the
		// trim crash cases: a trimmed journal cannot fall back).
		return s.dropSums(id, o.Attr.Size)
	}
	if err != nil {
		return err
	}
	if err := s.dropSums(id, o.Attr.Size); err != nil {
		return err
	}
	if err := s.data.Unlink(ctx, objectPath(id)+"/payload"); err != nil {
		return err
	}
	_ = s.point(ctx, failpoint.StoragePayloadUnlinked)
	return s.data.SyncDir(ctx, objectPath(id))
}
func (s *Store) readable(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !s.ready {
		return fsapi.Unavailable
	}
	return nil
}
func (s *Store) directory(id fsapi.ObjectID) error {
	return isDirectory(s, id)
}
func cloneEntry(e Entry) Entry {
	if e.Target != nil {
		v := *e.Target
		e.Target = &v
	}
	return e
}
func compareRef(a, b Reference) int {
	if c := lessID(a.Parent, b.Parent); c != 0 {
		return c
	}
	return bytes.Compare([]byte(a.Name), []byte(b.Name))
}

func cloneOperation(op Operation) Operation {
	op.Data = slices.Clone(op.Data)
	op.Participants = slices.Clone(op.Participants)
	op.Objects = slices.Clone(op.Objects)
	for i := range op.Objects {
		op.Objects[i].After = cloneObject(op.Objects[i].After)
	}
	op.Entries = slices.Clone(op.Entries)
	for i := range op.Entries {
		op.Entries[i].Before = cloneEntry(op.Entries[i].Before)
		op.Entries[i].After = cloneEntry(op.Entries[i].After)
	}
	op.Pins = slices.Clone(op.Pins)
	for i := range op.Pins {
		if op.Pins[i].Before != nil {
			p := *op.Pins[i].Before
			op.Pins[i].Before = &p
		}
	}
	return op
}
func operationBytes(op Operation) ([]byte, error) {
	op = cloneOperation(op)
	for i := range op.Objects {
		for j := range op.Objects[i].After.References {
			r := &op.Objects[i].After.References[j]
			r.Name = base64.StdEncoding.EncodeToString([]byte(r.Name))
		}
	}
	for i := range op.Entries {
		op.Entries[i].Before.Name = base64.StdEncoding.EncodeToString([]byte(op.Entries[i].Before.Name))
		op.Entries[i].After.Name = base64.StdEncoding.EncodeToString([]byte(op.Entries[i].After.Name))
	}
	return json.Marshal(op)
}
