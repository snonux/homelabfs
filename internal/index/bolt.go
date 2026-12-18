package index

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"time"

	bolt "go.etcd.io/bbolt"
)

// BoltOptions configure a bbolt index.
type BoltOptions struct {
	// NoSync skips every fsync of the index. Step S3 sets it: the index is a
	// derived cache, rebuilt from the payload at every start, so no crash
	// argument relies on it reaching the disk.
	NoSync bool
	// Timeout bounds the wait for the file lock (default 1 s), so a second
	// open of the same file fails instead of hanging.
	Timeout time.Duration
	// Layout selects the format; nil is V1, the S3 index.
	Layout *Layout
}

type boltIndex struct {
	db     *bolt.DB
	layout *Layout
}

// minMmap is the address space mapped from the start (design 5.7: at least
// 1 GiB, twice the file size), so a growing index rarely remaps.
const minMmap = 1 << 30

// OpenBolt opens or creates a bbolt index at path with mode 0600. It creates
// the buckets of the layout and its format marker in an empty file and
// refuses a file whose marker is another layout (ErrVersion). It selects
// the map freelist, kept synced (D1).
func OpenBolt(path string, o BoltOptions) (Index, error) {
	if o.Timeout == 0 {
		o.Timeout = time.Second
	}
	mmap := minMmap
	if info, err := os.Stat(path); err == nil && 2*info.Size() > int64(mmap) {
		mmap = int(2 * info.Size())
	}
	db, err := bolt.Open(path, 0o600, &bolt.Options{Timeout: o.Timeout, NoSync: o.NoSync, NoGrowSync: o.NoSync, FreelistType: bolt.FreelistMapType, InitialMmapSize: mmap})
	if err != nil {
		return nil, fmt.Errorf("open index: %w", err)
	}
	b := &boltIndex{db, layoutOr(o.Layout)}
	err = b.Update(func(w Writer) error {
		tx := w.(*boltTx).tx
		for _, name := range b.layout.Buckets {
			if _, e := tx.CreateBucketIfNotExists([]byte(name)); e != nil {
				return e
			}
		}
		// A bucket this layout does not know means another version.
		return errors.Join(tx.ForEach(func(name []byte, _ *bolt.Bucket) error {
			return b.layout.knownBucket(string(name))
		}), b.layout.initFormat(w))
	})
	if err != nil {
		_ = db.Close()
		if errors.Is(err, ErrBucket) {
			err = fmt.Errorf("%w: %v", ErrVersion, err)
		}
		return nil, err
	}
	return b, nil
}

func (b *boltIndex) View(fn func(Reader) error) error {
	return b.db.View(func(tx *bolt.Tx) error { return fn(&boltTx{tx, b.layout}) })
}

func (b *boltIndex) Update(fn func(Writer) error) error {
	return b.db.Update(func(tx *bolt.Tx) error { return fn(&boltTx{tx, b.layout}) })
}

func (b *boltIndex) Close() error { return b.db.Close() }

type boltTx struct {
	tx     *bolt.Tx
	layout *Layout
}

func (t *boltTx) bucket(name string) (*bolt.Bucket, error) {
	if err := t.layout.knownBucket(name); err != nil {
		return nil, err
	}
	b := t.tx.Bucket([]byte(name))
	if b == nil {
		return nil, fmt.Errorf("%w: bucket %s missing", ErrCorrupt, name)
	}
	return b, nil
}

func (t *boltTx) Get(bucket string, key []byte) ([]byte, bool, error) {
	b, err := t.bucket(bucket)
	if err != nil {
		return nil, false, err
	}
	counted(1)
	raw := b.Get(key)
	if raw == nil {
		return nil, false, nil
	}
	v, err := unseal(bucket, key, raw)
	return v, err == nil, err
}

func (t *boltTx) Scan(bucket string, prefix, from []byte, limit int, fn func(key, value []byte) error) error {
	b, err := t.bucket(bucket)
	if err != nil {
		return err
	}
	if bytes.Compare(from, prefix) < 0 {
		from = prefix
	}
	c := b.Cursor()
	for k, raw := c.Seek(from); k != nil && limit > 0 && bytes.HasPrefix(k, prefix); k, raw = c.Next() {
		limit--
		counted(1)
		v, e := unseal(bucket, k, raw)
		if e != nil {
			return e
		}
		if e = fn(bytes.Clone(k), v); e != nil {
			return e
		}
	}
	return nil
}

func (t *boltTx) Put(bucket string, key, value []byte) error {
	b, err := t.bucket(bucket)
	if err != nil {
		return err
	}
	counted(1)
	return b.Put(bytes.Clone(key), seal(bucket, key, value))
}

func (t *boltTx) Delete(bucket string, key []byte) error {
	b, err := t.bucket(bucket)
	if err != nil {
		return err
	}
	counted(1)
	return b.Delete(key)
}
