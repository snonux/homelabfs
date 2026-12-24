package storage

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/google/btree"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/index"
)

// The interval layer (storage step S4b; plan 2.2, design 5.3). The catalog
// lives in the HFSIDX 2.0 index; the changes not yet committed to it live
// in two in-memory layers, each an ordered map of changed and deleted keys
// per bucket: the current layer, which commands write, and the closing
// layer, cut from it and waiting for its commit (committer.go). A read goes
// current layer, closing layer, then one short read transaction of the
// index. Since B4 the layer is the store's catalog: there are no maps.
//
// The running totals and set digests describe the whole catalog (index plus
// both layers). A cut takes a copy of them, so checkpoint K holds the values
// at cut K whatever the worker merges while K is being committed.

// layerRec is one changed key; a nil value is a deletion.
type layerRec struct {
	key   string
	value []byte
}

func layerLess(a, b layerRec) bool { return a.key < b.key }

type layer struct {
	buckets map[string]*btree.BTreeG[layerRec]
	// keys and size count every set (a rewrite of a key counts again): an
	// upper bound of the layer's memory, for the cut triggers.
	keys, size int
	since      time.Time // first change, for the dirty-time trigger
	// payloads are the payload files written or truncated in the
	// interval: C1 fsyncs them before the commit when Reuse is on (S5).
	payloads map[fsapi.ObjectID]bool
}

func (l *layer) payload(id fsapi.ObjectID) {
	if l.payloads == nil {
		l.payloads = map[fsapi.ObjectID]bool{}
	}
	l.payloads[id] = true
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
	if l.keys == 0 {
		l.since = time.Now()
	}
	l.keys++
	l.size += len(key) + len(value) + 48
	t.ReplaceOrInsert(layerRec{string(key), value})
}

// first returns the layer's first record of bucket with the prefix at or
// after from: one seek.
func (l *layer) first(bucket, prefix, from string) (layerRec, bool) {
	var out layerRec
	found := false
	if t := l.buckets[bucket]; t != nil {
		t.AscendGreaterOrEqual(layerRec{key: from}, func(r layerRec) bool {
			out, found = r, strings.HasPrefix(r.key, prefix)
			return false
		})
	}
	return out, found
}

// layerTotals are the running counts per bucket, the logical bytes of the
// objects and of the orphans, and the active pins.
type layerTotals struct {
	records     map[string]int
	bytes       Bytes
	orphanBytes Bytes
	activePins  int
	payload     PayloadUse
}

func (t layerTotals) clone() layerTotals {
	t.records = maps.Clone(t.records)
	return t
}

// layered is the catalog read through the layers and the index. Its fields
// are guarded by the store's mutex, except what the committer reads off
// the worker: the closing layer (not changed after its cut) and ix.
type layered struct {
	ix               index.Index
	volume           fsapi.UUID
	root             fsapi.ObjectID
	current, closing *layer
	totals           layerTotals
	digests          index.Digests
	// err is the first failure of a read, a write or a commit. It is
	// sticky: the store serves nothing until it is rebuilt.
	err error
	// stopping, if set, is told of the first failure just before err is set (Store.OnStop).
	stopping func(error)
	// slice bounds the index records of one read transaction in a scan.
	slice int
	// epoch counts the cuts; job is the commit of the closing layer.
	epoch   uint64
	job     *commitJob
	trigger trigger
	// mark is the journal position the catalog holds (S5, A2): the last
	// selected frame applied or noted. A cut copies it into its record
	// as Through and Applied; zero (none) before the first note.
	mark index.Mark
	// seal is the last SEAL noted before the newest applied frame and
	// cutSeal the one at the last cut (S6): a cut's next_floor is the last
	// SEAL at or below the previous cut's mark (design 5.5).
	seal, cutSeal index.Mark
	// blind is a test mutant: the bucket whose layer records reads ignore.
	blind string
}

var errCutPending = errors.New("storage: previous cut not committed")

func newLayered(ix index.Index, volume fsapi.UUID, root fsapi.ObjectID) *layered {
	return &layered{ix: ix, volume: volume, root: root, current: newLayer(), totals: layerTotals{records: map[string]int{}}, slice: scanSlice, trigger: triggerFor(0)}
}

// fail records the first error and returns it, as an I/O error.
func (l *layered) fail(err error) error {
	if err == nil {
		return nil
	}
	err = indexErr(err)
	if !errors.Is(err, fsapi.IO) {
		err = fmt.Errorf("%w: catalog index: %v", fsapi.IO, err)
	}
	if l.err == nil {
		l.stops(err)
		l.err = err
	}
	return err
}

func (l *layered) stops(err error) {
	if l.stopping != nil {
		l.stopping(err)
	}
}

// get reads one record: current layer, closing layer, index.
func (l *layered) get(bucket string, key []byte) ([]byte, bool, error) {
	if l.err != nil {
		return nil, false, l.err
	}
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
	return v, ok, l.fail(err)
}

// write records one change in the current layer and moves the totals and
// set digests by it. A nil value deletes.
func (l *layered) write(bucket string, key, value []byte) {
	old, had, err := l.get(bucket, key)
	if err != nil {
		return
	}
	if !had {
		old = nil
		if value == nil {
			return
		}
	}
	if err = l.totals.change(l.root, bucket, old, value); err != nil {
		_ = l.fail(err)
		return
	}
	l.digests.Change(bucket, key, old, value)
	l.current.set(bucket, key, value)
}

func (t *layerTotals) change(root fsapi.ObjectID, bucket string, old, value []byte) error {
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
			t.bytes = moveBytes(t.bytes, sign, o.Attr.Size)
			t.payload.Now += int64(sign) * PayloadDisk(o.Attr.Size)
			if o.Attr.Object != root && o.Attr.Nlink == 0 && len(o.References) == 0 {
				t.orphanBytes = moveBytes(t.orphanBytes, sign, o.Attr.Size)
			}
		case index.Pins:
			p, err := index.DecodePin(v)
			if err != nil {
				return err
			}
			t.activePins += sign * boolInt(p.Active)
		}
	}
	t.payload.Peak = max(t.payload.Peak, t.payload.Now)
	return nil
}

func moveBytes(b Bytes, sign int, n int64) Bytes {
	if sign < 0 {
		return b.Sub(n)
	}
	return b.Add(n)
}

// scanSlice is the default of layered.slice.
const scanSlice = 256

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
	return page, l.fail(err)
}

// scan visits up to limit live records of bucket with the prefix, at or
// after from, in key order, through the layers and the index, until fn
// returns false. It merges
// one seek per layer and step with index pages of at most l.slice records
// (one read transaction each), so its work is the records it passes, not
// the size of the layers or of the index.
func (l *layered) scan(bucket string, prefix, from []byte, limit int, fn func(k string, v []byte) bool) error {
	if l.err != nil {
		return l.err
	}
	if bytes.Compare(from, prefix) < 0 {
		from = prefix
	}
	cursor := string(from)
	var page []layerRec
	pageDone := false
	for left := limit; left > 0; {
		if len(page) == 0 && !pageDone {
			n := l.slice
			if left < n {
				n = left + 1 // one more: a layer may hide one
			}
			var err error
			if page, err = l.indexPage(bucket, prefix, []byte(cursor), n); err != nil {
				return err
			}
			pageDone = len(page) < n
		}
		r, ok := l.next(bucket, string(prefix), cursor, page)
		if !ok {
			return nil
		}
		if len(page) > 0 && page[0].key == r.key {
			page = page[1:]
		}
		cursor = r.key + "\x00"
		if r.value != nil {
			if !fn(r.key, r.value) {
				return nil
			}
			left--
		}
	}
	return nil
}

// next returns the smallest key at or after cursor among the layers and
// the head of the index page; on a tie the current layer wins, then the
// closing layer, then the index.
func (l *layered) next(bucket, prefix, cursor string, page []layerRec) (layerRec, bool) {
	var best layerRec
	found := false
	for _, ly := range []*layer{l.current, l.closing} {
		if ly == nil || bucket == l.blind {
			continue
		}
		if r, ok := ly.first(bucket, prefix, cursor); ok && (!found || r.key < best.key) {
			best, found = r, true
		}
	}
	if len(page) > 0 && (!found || page[0].key < best.key) {
		best, found = page[0], true
	}
	return best, found
}

// all visits every live record of bucket in key order.
func (l *layered) all(bucket string, fn func(k string, v []byte)) error {
	return l.scan(bucket, nil, nil, maxInt, func(k string, v []byte) bool { fn(k, v); return true })
}

const maxInt = int(^uint(0) >> 1)
