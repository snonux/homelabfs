package storage

import (
	"bytes"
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
