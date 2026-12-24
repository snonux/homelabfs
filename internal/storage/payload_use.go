package storage

// PayloadUse bounds what the payload files take on disk, by the sizes of all objects, holes
// included: now, and the most at once since the store was built or reopened.
type PayloadUse struct{ Now, Peak int64 }

const (
	payloadBlock  = 4 << 10
	payloadRecord = 128 << 10
	// payloadMost keeps the sums of absurd sizes from overflowing. No budget admits them.
	payloadMost = 1 << 40
)

// PayloadDisk bounds what a payload of size bytes takes on disk: whole blocks of 4 KiB, and
// whole records once it has more than one, as ZFS without compression has them.
func PayloadDisk(size int64) int64 {
	unit := int64(payloadBlock)
	if size > payloadRecord {
		unit = payloadRecord
	}
	return (min(max(size, 0), payloadMost) + unit - 1) / unit * unit
}

// PayloadUse is a running sum, read in constant time.
func (s *Store) PayloadUse() PayloadUse {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cat.totals.payload
}
