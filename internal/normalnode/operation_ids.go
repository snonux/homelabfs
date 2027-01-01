package normalnode

import (
	"crypto/rand"
	"encoding/binary"
	"io"
	"sync"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// operationIDs is a row of IDs for operations of this node on a volume with transactions: the
// same ten bytes for the life of the Replication, and a number that only grows
// (docs/spec/Transactions/23-no-end-of-the-ledger.md, item 4). So the IDs of one launch follow each
// other, and whoever must remember them all for good can keep the highest one (record.Operations).
//
// The ten bytes are drawn and not made from the launch: no second Replication, in this process or
// in one that came back with the same names, can begin the same row again. An ID that was given
// out is used up, whatever becomes of its request, and no order of arrival follows from it. A
// machine that goes on from a snapshot of its memory would repeat numbers, as it repeats its launch
// and its place in the journal: A's ledger has them, and refuses.
type operationIDs struct {
	mu     sync.Mutex
	random io.Reader // nil: crypto/rand. Only tests set it.
	prefix [10]byte
	drawn  bool
	last   uint64
}

// lastOperation is the highest number that six bytes hold.
const lastOperation = 1<<48 - 1

// next is the next ID. An error gives out none.
func (o *operationIDs) next() (fsapi.UUID, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.drawn {
		random := o.random
		if random == nil {
			random = rand.Reader
		}
		var prefix [10]byte
		if _, err := io.ReadFull(random, prefix[:]); err != nil {
			return fsapi.UUID{}, err
		}
		o.prefix, o.drawn = prefix, true
	}
	if o.last == lastOperation {
		return fsapi.UUID{}, fsapi.NoSpace
	}
	o.last++
	var number [8]byte
	binary.BigEndian.PutUint64(number[:], o.last)
	var id fsapi.UUID
	copy(id[:], o.prefix[:])
	copy(id[10:], number[2:])
	return id, nil
}
