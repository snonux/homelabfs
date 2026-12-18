package storage

import (
	"bytes"
	"errors"
	"fmt"
	"strings"

	"github.com/google/btree"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/index"
)

// The interval layer (storage step S4b, commit B3; plan 2.2, design 5.3).
// The catalog lives in an HFSIDX 2.0 index; the changes not yet committed to
// it live in two in-memory layers, each an ordered map of changed and
// deleted keys per bucket: the current layer, which commands write, and the
// closing layer, cut from it and waiting for its commit. A read goes current
// layer, closing layer, then one short read transaction of the index.
//
// At B3 the layer is a shadow: a store gets one only from attachLayer (tests),
// every merge and every wholesale load also write it, and nothing reads it
// but the differential test. The maps stay the source of truth. B4 makes
// the layer the catalog and schedules cut and commit on a committer.

// layerRec is one changed key; a nil value is a deletion.
type layerRec struct {
	key   string
	value []byte
}

func layerLess(a, b layerRec) bool { return a.key < b.key }

type layer struct {
	buckets map[string]*btree.BTreeG[layerRec]
	records int
}

func newLayer() *layer { return &layer{buckets: map[string]*btree.BTreeG[layerRec]{}} }

// lookup returns the layer's record for key: found false if the layer does
// not touch the key.
func (l *layer) lookup(bucket string, key []byte) (layerRec, bool) {
	t := l.buckets[bucket]
	if t == nil {
		return layerRec{}, false
	}
	return t.Get(layerRec{key: string(key)})
}

func (l *layer) set(bucket string, key, value []byte) {
	t := l.buckets[bucket]
	if t == nil {
		t = btree.NewG(16, layerLess)
		l.buckets[bucket] = t
	}
	if _, had := t.ReplaceOrInsert(layerRec{string(key), value}); !had {
		l.records++
	}
}

// ascend visits the layer's records of bucket with the prefix, at or after
// from, in key order.
func (l *layer) ascend(bucket string, prefix, from []byte, fn func(layerRec) bool) {
	if t := l.buckets[bucket]; t != nil {
		t.AscendGreaterOrEqual(layerRec{key: string(from)}, func(r layerRec) bool {
			return strings.HasPrefix(r.key, string(prefix)) && fn(r)
		})
	}
}

// layerTotals are the running counts per bucket, the logical bytes of
// the objects and the active pins.
type layerTotals struct {
	records    map[string]int
	bytes      Bytes
	activePins int
}

// layered is the catalog read through the layers and the index. It is not
// safe for concurrent use: its callers hold the store's mutex (B4 adds the
// committer's own synchronization).
type layered struct {
	ix               index.Index
	volume           fsapi.UUID
	current, closing *layer
	totals           layerTotals
	digests          index.Digests
	// err is the first failure of a shadow write; the differential test
	// checks it (a shadow cannot fail an Apply at B3).
	err error
	// blind is a test mutant: the bucket whose layer records reads ignore.
	blind string
	// slice bounds the index records of one read transaction in a scan.
	slice int
}

var errCutPending = errors.New("storage: previous cut not committed")

func newLayered(ix index.Index, volume fsapi.UUID) *layered {
	return &layered{ix: ix, volume: volume, current: newLayer(), totals: layerTotals{records: map[string]int{}}, slice: scanSlice}
}

// get reads one record: current layer, closing layer, index.
func (l *layered) get(bucket string, key []byte) ([]byte, bool, error) {
	for _, ly := range []*layer{l.current, l.closing} {
		if ly == nil || bucket == l.blind {
			continue
		}
		if r, ok := ly.lookup(bucket, key); ok {
			return r.value, r.value != nil, nil
		}
	}
	var v []byte
	var ok bool
	err := l.ix.View(func(r index.Reader) (e error) { v, ok, e = r.Get(bucket, key); return })
	return v, ok, err
}

// write records one change in the current layer and moves the totals and
// set digests by it. A nil value deletes.
func (l *layered) write(bucket string, key, value []byte) {
	if l.err != nil {
		return
	}
	old, had, err := l.get(bucket, key)
	if err != nil {
		l.err = err
		return
	}
	if !had {
		old = nil
		if value == nil {
			return
		}
	}
	if err = l.totals.change(bucket, old, value); err != nil {
		l.err = err
		return
	}
	l.digests.Change(bucket, key, old, value)
	l.current.set(bucket, key, value)
}

func (t *layerTotals) change(bucket string, old, value []byte) error {
	for i, v := range [][]byte{old, value} {
		if v == nil {
			continue
		}
		sign := 2*i - 1 // -1 for old, +1 for the new value
		t.records[bucket] += sign
		switch bucket {
		case index.Objects:
			o, err := index.DecodeObject(v)
			if err != nil {
				return err
			}
			if sign < 0 {
				t.bytes = t.bytes.Sub(o.Attr.Size)
			} else {
				t.bytes = t.bytes.Add(o.Attr.Size)
			}
		case index.Pins:
			p, err := index.DecodePin(v)
			if err != nil {
				return err
			}
			t.activePins += sign * boolInt(p.Active)
		}
	}
	return nil
}

// cut moves the current layer to closing (design C1-C3 are S5's). It
// refuses while the previous cut is uncommitted.
func (l *layered) cut() error {
	if l.closing != nil {
		return errCutPending
	}
	l.closing, l.current = l.current, newLayer()
	return nil
}

// commit writes the closing layer into the index in one update and drops
// it (design C4, C6). Synchronous at B3; B4 runs it on a committer.
func (l *layered) commit() error {
	if l.closing == nil {
		return nil
	}
	err := l.ix.Update(func(w index.Writer) error {
		for bucket, t := range l.closing.buckets {
			var err error
			t.Ascend(func(r layerRec) bool {
				if r.value == nil {
					err = w.Delete(bucket, []byte(r.key))
				} else {
					err = w.Put(bucket, []byte(r.key), r.value)
				}
				return err == nil
			})
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("%w: index commit: %v", fsapi.IO, err)
	}
	l.closing = nil
	return nil
}

// scanSlice is the default of layered.slice.
const scanSlice = 256

// layerRange merges the closing and current records of bucket with the
// prefix at or after from, in key order; current wins on a tie.
func (l *layered) layerRange(bucket string, prefix, from []byte) []layerRec {
	var tiers [2][]layerRec
	for i, ly := range []*layer{l.closing, l.current} {
		if ly != nil && bucket != l.blind {
			ly.ascend(bucket, prefix, from, func(r layerRec) bool { tiers[i] = append(tiers[i], r); return true })
		}
	}
	old, cur := tiers[0], tiers[1]
	out := make([]layerRec, 0, len(old)+len(cur))
	for len(old) > 0 || len(cur) > 0 {
		switch {
		case len(cur) == 0 || len(old) > 0 && old[0].key < cur[0].key:
			out, old = append(out, old[0]), old[1:]
		default:
			if len(old) > 0 && old[0].key == cur[0].key {
				old = old[1:]
			}
			out, cur = append(out, cur[0]), cur[1:]
		}
	}
	return out
}

// indexPage reads up to n index records of bucket with the prefix at or
// after from, in one short read transaction.
func (l *layered) indexPage(bucket string, prefix, from []byte, n int) ([]layerRec, error) {
	var page []layerRec
	err := l.ix.View(func(r index.Reader) error {
		return r.Scan(bucket, prefix, from, n, func(k, v []byte) error {
			page = append(page, layerRec{string(k), v})
			return nil
		})
	})
	return page, err
}

// scan visits up to limit live records of bucket with the prefix, at or
// after from, in key order, through the layers and the index. The index is
// read in slices of l.slice records, one read transaction each; the
// layers' records in the range are merged in.
func (l *layered) scan(bucket string, prefix, from []byte, limit int, fn func(k string, v []byte)) error {
	if bytes.Compare(from, prefix) < 0 {
		from = prefix
	}
	over := l.layerRange(bucket, prefix, from)
	left := limit
	emit := func(r layerRec) {
		if r.value != nil && left > 0 {
			fn(r.key, r.value)
			left--
		}
	}
	for cursor := from; left > 0; {
		page, err := l.indexPage(bucket, prefix, cursor, l.slice)
		if err != nil {
			return err
		}
		for _, r := range page {
			for len(over) > 0 && over[0].key < r.key {
				emit(over[0])
				over = over[1:]
			}
			if len(over) > 0 && over[0].key == r.key {
				r, over = over[0], over[1:] // the layer's change wins
			}
			emit(r)
		}
		if len(page) < l.slice {
			break
		}
		cursor = append([]byte(page[len(page)-1].key), 0)
	}
	for _, r := range over {
		emit(r)
	}
	return nil
}
