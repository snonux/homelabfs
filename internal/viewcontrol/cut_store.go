package viewcontrol

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	bolt "go.etcd.io/bbolt"
)

// Retained cut store (task c45).
//
// Each retained source cut (ledger.Sources) is stored once, as its own JSON
// value under its sourceKey in the nested cutBucket of the EnrollmentVersion
// bucket. The protected ledger value ("state") names every cut by key in
// Cuts, with the cut's metadata (cutRef). Before c45 the cuts sat inside the
// ledger value, so every save rewrote and fsynced every retained payload
// (docs/lab/T5-speed-profile.md: 13 MB per save at 4 MiB).
//
// Durability (docs/lab/C45-retained-cut-store.md):
//   - save writes a new cut, deletes a dropped cut and writes the ledger value
//     that names exactly the remaining cuts in ONE bbolt transaction, so no
//     crash leaves a ledger that names a missing cut, or a cut no ledger
//     names. The "cuts-staged" failpoint sits inside that transaction, after
//     the cut writes and before the ledger value; failing it rolls back both.
//   - a cut is deleted only by a save whose ledger value no longer names it.
//   - loadLedger refuses (fsapi.Stale) a missing cut, a cut the ledger does
//     not name, a cut whose content does not match its key (sourceKey binds
//     Through and the State hash) or its cutRef (the other fields).
//   - the ledger value binds every field of every cut (key plus cutRef), so
//     hash(value), the restart digest (restart.go), covers the cut bucket.
//   - LedgerBytes counts the ledger value plus every stored cut value.
var cutBucket = []byte("cuts")

// cutRef is the ledger's reference to one retained cut stored under its
// sourceKey, which is digest(Through)+hash(State). Together the key and the
// ref fix every field of fsservice.ControlledViewSource: Journal, Through,
// Visibility and Applied here, State by its hash in the key and its length
// in StateBytes.
type cutRef struct {
	Journal    fsservice.ControlledJournal
	Through    record.FrameRef
	Visibility fsapi.UUID
	Applied    fsapi.Position
	StateBytes int
}

// refOf is source's cutRef.
func refOf(source fsservice.ControlledViewSource) cutRef {
	return cutRef{Journal: source.Journal, Through: source.Through, Visibility: source.Visibility, Applied: source.Applied, StateBytes: len(source.State)}
}

// encodeLedger is the protected encoding of s: the cuts appear only as refs
// (Cuts), never with their State. It is what rawState returns, what save
// writes as the ledger value and what Facts receive.
func encodeLedger(s ledger) ([]byte, error) {
	s.Cuts = make(map[string]cutRef, len(s.Sources))
	for key, source := range s.Sources {
		s.Cuts[key] = refOf(source)
	}
	return json.Marshal(s)
}

// cutChanges is one save's change to the cut bucket: the encoded cuts to put
// and the stored keys to delete, plus the bytes the save counts against
// LedgerBytes (the ledger value and every cut value that remains).
type cutChanges struct {
	put     map[string][]byte
	deleted []string
	counted int
}

// written is the bytes a save of a ledger value of value bytes writes:
// that value and every cut it puts.
func (changes cutChanges) written(value int) int {
	for _, cut := range changes.put {
		value += len(cut)
	}
	return value
}

// storedCut is what the controller knows of one committed cut value: its
// reference (with its key it fixes the whole cut) and its length.
type storedCut struct {
	ref   cutRef
	bytes int
}

// pendingCuts compares the retained cuts with the committed cut bucket
// (c.stored). Only a cut not stored yet is encoded, once. A stored cut whose
// key and reference match is not rewritten: they fix its whole content. A
// retained cut under a stored key with another reference (no controller
// path makes one: remember keeps the first cut of a key, and source
// restoration replaces a cut only by an identical one) is written again.
func (c *Controller) pendingCuts(value int) (cutChanges, error) {
	changes := cutChanges{put: map[string][]byte{}, counted: value}
	for key, source := range c.state.Sources {
		if stored, ok := c.stored[key]; ok && stored.ref == refOf(source) {
			changes.counted += stored.bytes
			continue
		}
		raw, err := json.Marshal(source)
		if err != nil {
			return changes, err
		}
		changes.put[key] = raw
		changes.counted += len(raw)
	}
	for key := range c.stored {
		if _, ok := c.state.Sources[key]; !ok {
			changes.deleted = append(changes.deleted, key)
		}
	}
	slices.Sort(changes.deleted)
	return changes, nil
}

// apply stages changes in the cut bucket of tx and then runs the
// "cuts-staged" failpoint, before the caller writes the ledger value in the
// same transaction. The failpoint runs only when a cut changes.
func (c *Controller) apply(tx *bolt.Tx, changes cutChanges) error {
	b := tx.Bucket([]byte(version)).Bucket(cutBucket)
	if b == nil {
		return fsapi.Stale
	}
	for _, key := range slices.Sorted(maps.Keys(changes.put)) {
		if err := b.Put([]byte(key), changes.put[key]); err != nil {
			return err
		}
	}
	for _, key := range changes.deleted {
		if err := b.Delete([]byte(key)); err != nil {
			return err
		}
	}
	if len(changes.put)+len(changes.deleted) == 0 {
		return nil
	}
	return c.fail("cuts-staged")
}

// committed records changes in c.stored once their transaction committed.
func (c *Controller) committed(changes cutChanges) {
	if c.stored == nil {
		c.stored = map[string]storedCut{}
	}
	for key, raw := range changes.put {
		c.stored[key] = storedCut{ref: refOf(c.state.Sources[key]), bytes: len(raw)}
	}
	for _, key := range changes.deleted {
		delete(c.stored, key)
	}
}

// loadCuts reads every cut the decoded ledger names (c.state.Cuts) from the
// cut bucket into c.state.Sources and returns the stored cut bytes. It
// refuses a missing or extra cut and a cut whose content does not match its
// key or ref; it does not verify the cuts against the service (New does).
func (c *Controller) loadCuts(b *bolt.Bucket) (int, error) {
	if b == nil || c.state.Cuts == nil {
		return 0, fsapi.Stale
	}
	limit := c.config.Authorization.Enrollment.Bounds.SourceBytes
	sources, stored, total := map[string]fsservice.ControlledViewSource{}, map[string]storedCut{}, 0
	err := b.ForEach(func(k, v []byte) error {
		ref, named := c.state.Cuts[string(k)]
		var source fsservice.ControlledViewSource
		if !named || v == nil || json.Unmarshal(v, &source) != nil || int64(len(source.State)) > limit {
			return fsapi.Stale
		}
		// This key binding (also checked in validateLedger) is what lets
		// heldStateHash (g45) trust a held cut's key instead of re-hashing its
		// State. Keep both checks: each is the other's defence in depth.
		if string(k) != sourceKey(source) || refOf(source) != ref {
			return fsapi.Stale
		}
		sources[string(k)], stored[string(k)] = source, storedCut{ref: ref, bytes: len(v)}
		total += len(v)
		return nil
	})
	if err != nil {
		return 0, err
	}
	if len(sources) != len(c.state.Cuts) {
		return 0, fsapi.Stale
	}
	c.state.Sources, c.state.Cuts, c.stored = sources, nil, stored
	return total, nil
}

// storedCutsMatch reports whether the committed cut bucket holds exactly
// the retained cuts, byte for byte as save would encode them. Restart uses it
// beside its byte compare of the ledger value; it encodes every cut.
func (c *Controller) storedCutsMatch(tx *bolt.Tx) bool {
	b := tx.Bucket([]byte(version)).Bucket(cutBucket)
	if b == nil {
		return false
	}
	n := 0
	if b.ForEach(func(_, _ []byte) error { n++; return nil }) != nil || n != len(c.state.Sources) {
		return false
	}
	for key, source := range c.state.Sources {
		raw, err := json.Marshal(source)
		if err != nil || !bytes.Equal(raw, b.Get([]byte(key))) {
			return false
		}
	}
	return true
}

// storedLengths reports whether lengths, the committed cut value lengths by
// key, are exactly what c.stored records.
func (c *Controller) storedLengths(lengths map[string]int) bool {
	if len(lengths) != len(c.stored) {
		return false
	}
	for key, n := range lengths {
		if stored, ok := c.stored[key]; !ok || stored.bytes != n {
			return false
		}
	}
	return true
}

// countedBytes is what a save of the current state counts against
// LedgerBytes: the ledger value plus every retained cut's stored value
// (encoded for a cut not stored yet). Tests compare peaks with it.
func (c *Controller) countedBytes() (int, error) {
	raw, err := c.rawState()
	if err != nil {
		return 0, err
	}
	changes, err := c.pendingCuts(len(raw))
	return changes.counted, err
}
