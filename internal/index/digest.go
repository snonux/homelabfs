package index

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
)

// Local set digests (design 4.1). A set digest is the XOR of
// SHA-256(bucket, key length, key, value) over the records of its buckets,
// value without the CRC. A put or delete changes it by one or two hashes.
// It detects accidents on this node only: XOR of hashes is linear, so a
// client choosing names and contents can build another set with the same
// value. It is never sent to another node nor written into an authenticated
// field (design 4.3).

// Digest is one local set digest.
type Digest [32]byte

// Group is one of the four set digests of the checkpoint record.
type Group int

// The groups: every bucket but Meta is in exactly one of them.
const (
	Catalog Group = iota // obj, ent, tomb, ret
	Payload              // sum
	Ledgers              // pin, op (and del from S5)
	Derived              // opid, pinobj, orph
	groups
)

// GroupOf returns the group of a bucket; false for Meta and unknown names.
func GroupOf(bucket string) (Group, bool) {
	switch bucket {
	case Objects, Entries, Tombs, Retired:
		return Catalog, true
	case Sum:
		return Payload, true
	case Pins, Receipts:
		return Ledgers, true
	case OperationIDs, PinsByObject, Orphans:
		return Derived, true
	}
	return 0, false
}

// RecordHash is SHA-256(bucket, key length, key, value). The bucket name is
// followed by a zero byte so no bucket name is a prefix of another's input.
func RecordHash(bucket string, key, value []byte) [32]byte {
	h := sha256.New()
	_, _ = h.Write([]byte(bucket))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write(binary.BigEndian.AppendUint32(nil, uint32(len(key))))
	_, _ = h.Write(key)
	_, _ = h.Write(value)
	var out [32]byte
	h.Sum(out[:0])
	return out
}

func (d *Digest) toggle(bucket string, key, value []byte) {
	h := RecordHash(bucket, key, value)
	for i := range d {
		d[i] ^= h[i]
	}
}

// Digests are the four set digests, indexed by Group.
type Digests [groups]Digest

// Change moves the digests by one record change: old is the value before
// (nil when the key was absent), value the value after (nil when deleted).
// An empty record (PinsByObject, Orphans) is a non-nil empty slice. A
// bucket outside every group is ignored.
func (d *Digests) Change(bucket string, key, old, value []byte) {
	g, ok := GroupOf(bucket)
	if !ok {
		return
	}
	if old != nil {
		d[g].toggle(bucket, key, old)
	}
	if value != nil {
		d[g].toggle(bucket, key, value)
	}
}

// recountSlice bounds the records one Scan call visits during Recount.
const recountSlice = 256

// Recount computes the set digests of every record r holds, for the
// buckets of layout. It is the full check of the running digests.
func Recount(r Reader, layout *Layout) (Digests, error) {
	var out Digests
	for _, b := range layoutOr(layout).Buckets {
		if _, ok := GroupOf(b); !ok {
			continue
		}
		if err := scanAll(r, b, func(k, v []byte) { out.Change(b, k, nil, v) }); err != nil {
			return Digests{}, fmt.Errorf("recount %s: %w", b, err)
		}
	}
	return out, nil
}

// scanAll visits every record of a bucket in slices of recountSlice.
func scanAll(r Reader, bucket string, fn func(k, v []byte)) error {
	var from []byte
	for {
		n := 0
		var last []byte
		err := r.Scan(bucket, nil, from, recountSlice, func(k, v []byte) error {
			fn(k, v)
			n, last = n+1, k
			return nil
		})
		if err != nil || n < recountSlice {
			return err
		}
		from = append(last, 0) // the next key after last
	}
}
