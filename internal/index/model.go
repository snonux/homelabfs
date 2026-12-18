package index

import (
	"bytes"
	"slices"
	"strings"
	"sync"

	"github.com/google/btree"
)

// Model is the in-memory index (design 5.7, measure 1). Its commit is atomic,
// and it keeps an undo record per commit so a test can lose the last commit
// or return to any earlier one (Rollback). It runs on vfs.Simulator, where
// bbolt cannot.
type Model struct {
	mu      sync.RWMutex
	wmu     sync.Mutex // serializes Update
	data    map[string]*btree.BTreeG[modelRec]
	undo    [][]undoRecord
	closed  bool
	history bool
	layout  *Layout
}

// modelRec is one stored record; the data of a bucket is ordered by key,
// so a scan is a seek plus the records it returns (storage step S4b).
type modelRec struct{ key, raw string }

func modelLess(a, b modelRec) bool { return a.key < b.key }

func newModelBucket() *btree.BTreeG[modelRec] { return btree.NewG(16, modelLess) }

// read returns a stored record of the committed data.
func (m *Model) read(bucket, key string) ([]byte, bool) {
	t := m.data[bucket]
	if t == nil {
		return nil, false
	}
	r, ok := t.Get(modelRec{key: key})
	return []byte(r.raw), ok
}

// store sets (ok) or deletes one record of the committed data.
func (m *Model) store(bucket, key string, raw []byte, ok bool) {
	if ok {
		m.data[bucket].ReplaceOrInsert(modelRec{key, string(raw)})
	} else {
		m.data[bucket].Delete(modelRec{key: key})
	}
}

type undoRecord struct {
	bucket, key string
	old         []byte
	existed     bool
}

// NewModel returns an empty model index of layout V1 with the format
// marker. With history, it keeps undo records for Rollback; without, it
// keeps none, so its memory follows the live records only.
func NewModel(history bool) *Model { return NewModelLayout(history, V1) }

// NewModelLayout is NewModel for a given layout (nil is V1).
func NewModelLayout(history bool, layout *Layout) *Model {
	layout = layoutOr(layout)
	m := &Model{data: map[string]*btree.BTreeG[modelRec]{}, history: history, layout: layout}
	for _, b := range layout.Buckets {
		m.data[b] = newModelBucket()
	}
	m.store(Meta, string(FormatKey), seal(Meta, FormatKey, layout.formatValue()), true)
	return m
}

// Commits returns the number of commits kept for Rollback.
func (m *Model) Commits() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.undo)
}

// Rollback undoes commits until n remain: the index as it was after commit n.
func (m *Model) Rollback(n int) {
	m.wmu.Lock()
	defer m.wmu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	for len(m.undo) > n {
		last := m.undo[len(m.undo)-1]
		m.undo = m.undo[:len(m.undo)-1]
		for i := len(last) - 1; i >= 0; i-- {
			u := last[i]
			m.store(u.bucket, u.key, u.old, u.existed)
		}
	}
}

// Corrupt flips one bit of a stored record, for tests of the CRC check.
// It reports whether the record existed.
func (m *Model) Corrupt(bucket string, key []byte) bool {
	m.wmu.Lock()
	defer m.wmu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	raw, ok := m.read(bucket, string(key))
	if !ok {
		return false
	}
	raw = bytes.Clone(raw)
	raw[0] ^= 1
	m.store(bucket, string(key), raw, true)
	return true
}

func (m *Model) View(fn func(Reader) error) error {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.closed {
		return ErrClosed
	}
	return fn(&modelTx{m: m})
}

func (m *Model) Update(fn func(Writer) error) error {
	m.wmu.Lock()
	defer m.wmu.Unlock()
	m.mu.RLock()
	closed := m.closed
	m.mu.RUnlock()
	if closed {
		return ErrClosed
	}
	// Changes go into an overlay; readers see none of them until commit.
	tx := &modelTx{m: m, pending: map[string]map[string]*[]byte{}}
	if err := fn(tx); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var undo []undoRecord
	for _, b := range m.layout.Buckets {
		keys := make([]string, 0, len(tx.pending[b]))
		for k := range tx.pending[b] {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			old, existed := m.read(b, k)
			if m.history {
				undo = append(undo, undoRecord{b, k, old, existed})
			}
			if v := tx.pending[b][k]; v == nil {
				m.store(b, k, nil, false)
			} else {
				m.store(b, k, *v, true)
			}
		}
	}
	if m.history {
		m.undo = append(m.undo, undo)
	}
	return nil
}

func (m *Model) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	return nil
}

type modelTx struct {
	m       *Model
	pending map[string]map[string]*[]byte // nil entry value: deleted
}

func (t *modelTx) raw(bucket, key string) ([]byte, bool) {
	if p, ok := t.pending[bucket][key]; ok {
		if p == nil {
			return nil, false
		}
		return *p, true
	}
	return t.m.read(bucket, key)
}

func (t *modelTx) Get(bucket string, key []byte) ([]byte, bool, error) {
	if err := t.m.layout.knownBucket(bucket); err != nil {
		return nil, false, err
	}
	counted(1)
	raw, ok := t.raw(bucket, string(key))
	if !ok {
		return nil, false, nil
	}
	v, err := unseal(bucket, key, raw)
	return v, err == nil, err
}

func (t *modelTx) Scan(bucket string, prefix, from []byte, limit int, fn func(key, value []byte) error) error {
	if err := t.m.layout.knownBucket(bucket); err != nil {
		return err
	}
	if bytes.Compare(from, prefix) < 0 {
		from = prefix
	}
	keys := t.scanKeys(bucket, string(prefix), string(from), limit)
	for _, k := range keys {
		if limit <= 0 {
			break
		}
		raw, ok := t.raw(bucket, k)
		if !ok {
			continue
		}
		limit--
		counted(1)
		v, err := unseal(bucket, []byte(k), raw)
		if err != nil {
			return err
		}
		if err = fn([]byte(k), v); err != nil {
			return err
		}
	}
	return nil
}

// scanKeys returns the keys a scan may visit, in order: the committed keys
// from a seek, at most limit plus the deletions pending in this
// transaction, merged with the pending puts in the range.
func (t *modelTx) scanKeys(bucket, prefix, from string, limit int) []string {
	var keys []string
	inRange := func(k string) bool { return strings.HasPrefix(k, prefix) && k >= from }
	for k := range t.pending[bucket] {
		if inRange(k) {
			keys = append(keys, k)
		}
	}
	want := limit + len(keys)
	t.m.data[bucket].AscendGreaterOrEqual(modelRec{key: from}, func(r modelRec) bool {
		if !strings.HasPrefix(r.key, prefix) || want <= 0 {
			return false
		}
		want--
		keys = append(keys, r.key)
		return true
	})
	slices.Sort(keys)
	return slices.Compact(keys)
}

func (t *modelTx) Put(bucket string, key, value []byte) error {
	if err := t.m.layout.knownBucket(bucket); err != nil {
		return err
	}
	if t.pending == nil {
		return ErrClosed // a read transaction
	}
	counted(1)
	if t.pending[bucket] == nil {
		t.pending[bucket] = map[string]*[]byte{}
	}
	v := seal(bucket, key, value)
	t.pending[bucket][string(key)] = &v
	return nil
}

func (t *modelTx) Delete(bucket string, key []byte) error {
	if err := t.m.layout.knownBucket(bucket); err != nil {
		return err
	}
	if t.pending == nil {
		return ErrClosed
	}
	counted(1)
	if t.pending[bucket] == nil {
		t.pending[bucket] = map[string]*[]byte{}
	}
	t.pending[bucket][string(key)] = nil
	return nil
}
