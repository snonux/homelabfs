package storage

import (
	"bytes"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/index"
	"git.buetow.org/homelabfs/internal/workstats"
)

// The full recount of the catalog records (S4b): totals and set digests of
// every catalog bucket, plus the derived buckets checked against the
// records they derive from (orph against obj, pinobj against pin, opid
// against op) and the live and removed names kept apart (ent against
// tomb). The sum bucket is not counted: the worker writes it directly, not
// through the layer, so neither the running digests nor the checkpoint
// record hold its group at S4 (the background pass checks its records
// against the payload instead).

// catalogBuckets are the buckets the recount covers.
var catalogBuckets = []string{index.Objects, index.Entries, index.Tombs, index.Pins, index.PinsByObject,
	index.Retired, index.Receipts, index.OperationIDs, index.Orphans}

// catalogSource reads one consistent catalog: through the layers, or the
// index alone.
type catalogSource interface {
	get(bucket string, key []byte) ([]byte, bool, error)
	each(bucket string, fn func(k, v []byte) error) error
}

type layeredSource struct{ l *layered }

func (s layeredSource) get(bucket string, key []byte) ([]byte, bool, error) {
	return s.l.get(bucket, key)
}

func (s layeredSource) each(bucket string, fn func(k, v []byte) error) error {
	var bad error
	err := s.l.scan(bucket, nil, nil, maxInt, func(k string, v []byte) bool {
		bad = fn([]byte(k), v)
		return bad == nil
	})
	return firstErr(err, bad)
}

// recounted is the result of a recount.
type recounted struct {
	totals  layerTotals
	digests index.Digests
}

// matches compares a recount with running totals and digests. The payload
// group is not compared (see above).
func (r recounted) matches(t layerTotals, d index.Digests) bool {
	d[index.Payload], r.digests[index.Payload] = index.Digest{}, index.Digest{}
	if d != r.digests || t.bytes != r.totals.bytes || t.orphanBytes != r.totals.orphanBytes || t.activePins != r.totals.activePins {
		return false
	}
	for _, b := range catalogBuckets {
		if t.records[b] != r.totals.records[b] {
			return false
		}
	}
	return true
}

// recount counts every catalog record of src and checks the derived ones.
func recount(src catalogSource, root fsapi.ObjectID) (recounted, error) {
	r := recounted{totals: layerTotals{records: map[string]int{}}}
	derived := map[string]int{}
	for _, b := range catalogBuckets {
		err := src.each(b, func(k, v []byte) error {
			if b == index.Objects || b == index.Entries || b == index.Tombs {
				workstats.Visited(1)
			}
			r.digests.Change(b, k, nil, v)
			if err := r.totals.change(root, b, nil, v); err != nil {
				return err
			}
			return crossCheck(src, root, b, k, v, derived)
		})
		if err != nil {
			return recounted{}, fmt.Errorf("recount %s: %w", b, err)
		}
	}
	t := r.totals.records
	if derived[index.Orphans] != t[index.Orphans] || t[index.PinsByObject] != t[index.Pins] || t[index.OperationIDs] != t[index.Receipts] {
		return recounted{}, fmt.Errorf("%w: derived catalog records differ from their sources", fsapi.IO)
	}
	return r, nil
}

// crossCheck checks one record against the records derived from it, and
// counts the orphans obj implies.
func crossCheck(src catalogSource, root fsapi.ObjectID, b string, k, v []byte, derived map[string]int) error {
	var key []byte
	var want []byte // nil: the derived key must be absent
	switch b {
	case index.Objects:
		o, err := index.DecodeObject(v)
		if err != nil || o.Attr.Object == root || o.Attr.Nlink != 0 || len(o.References) != 0 {
			return err
		}
		derived[index.Orphans]++
		key, want = k, []byte{}
		b = index.Orphans
	case index.Entries:
		key, b = k, index.Tombs
	case index.Pins:
		p, err := index.DecodePin(v)
		if err != nil {
			return err
		}
		id, _ := index.ParseUUIDKey(k)
		key, want, b = index.PairKey(p.Object.Allocation, id), []byte{}, index.PinsByObject
	case index.Receipts:
		r, err := index.DecodeReceipt(v)
		if err != nil {
			return err
		}
		key, want, b = index.UUIDKey(r.ID), k, index.OperationIDs
	default:
		return nil
	}
	got, ok, err := src.get(b, key)
	if err != nil {
		return err
	}
	if ok != (want != nil) || ok && !bytes.Equal(got, want) {
		return fmt.Errorf("%w: %s record %x does not match its source", fsapi.IO, b, key)
	}
	return nil
}

// errNoRecord: the index has no checkpoint record yet (nothing committed).
var errNoRecord = fmt.Errorf("%w: index has no checkpoint record", fsapi.IO)

// errIndexMoved: a commit landed while the index was recounted; the
// recount mixed two cuts and says nothing.
var errIndexMoved = errors.New("index committed during the recount")

// loadRecord reads the checkpoint record of the index, if any.
func loadRecord(ix index.Index) (index.Checkpoint, bool, error) {
	var raw []byte
	var ok bool
	if err := ix.View(func(r index.Reader) (e error) { raw, ok, e = r.Get(index.Meta, index.StateKey); return }); err != nil || !ok {
		return index.Checkpoint{}, false, err
	}
	c, err := index.DecodeCheckpoint(raw)
	return c, err == nil, err
}

// checkIndex is the index part of the background pass (plan section 6):
// it recounts the committed catalog in the index alone, in read
// transactions of at most scanSlice records, checks the derived buckets
// and compares totals and set digests (the payload group excepted) with
// the checkpoint record. A commit during the recount (the record's epoch
// moved) returns errIndexMoved; a mismatch an IO error. It returns the
// record it checked. between, if not nil, runs after the recount (tests).
func checkIndex(ix index.Index, volume fsapi.UUID, root fsapi.ObjectID, between func()) (index.Checkpoint, error) {
	rec, ok, err := loadRecord(ix)
	if err != nil || !ok {
		return rec, firstErr(err, errNoRecord)
	}
	r, err := recount(layeredSource{newLayered(ix, volume, root)}, root)
	if between != nil {
		between()
	}
	after, _, e := loadRecord(ix)
	switch {
	case e != nil:
		return rec, e
	case after.Epoch != rec.Epoch:
		return rec, errIndexMoved
	case err != nil:
		return rec, err
	case recordTotals(r.totals) != rec.Totals || payloadless(r.digests) != payloadless(rec.Digests):
		return rec, fmt.Errorf("%w: index totals or set digests differ from checkpoint record %d", fsapi.IO, rec.Epoch)
	}
	return rec, nil
}

// payloadless clears the payload group, which the record does not hold at
// S4 (see above).
func payloadless(d index.Digests) index.Digests {
	d[index.Payload] = index.Digest{}
	return d
}
