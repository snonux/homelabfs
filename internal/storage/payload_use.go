package storage

import (
	"context"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// PayloadUse is the sum of PayloadOf for all objects: now, and the most at once since the store was
// built or reopened. It does not know what was cut, so the disk reserve counts by the journal instead
// (fsservice, disk_payload.go).
type PayloadUse struct{ Now, Peak int64 }

// The bounds are for blocks of 4 KiB, and for ZFS with copies=1, sectors of up to 4 KiB, no
// compression and records of 8 to 128 KiB.
const (
	payloadBlock  = 4 << 10
	payloadRecord = 128 << 10
	// payloadFile is for what a file takes besides its data, an empty one too: on ZFS its
	// dnode. 512 bytes were measured there (FreeBSD 15.1).
	payloadFile = 4 << 10
	// payloadIndirect is for the indirect blocks of a file of more than one record: two
	// levels, two copies of each, a sector at least. payloadPointers is the part of the data
	// that their block pointers take: 128 bytes, twice, for each record of 8 KiB. With records
	// of 128 KiB it is a sixteenth of that, so there this part is mostly air.
	payloadIndirect = 16 << 10
	payloadPointers = 32
	// payloadMost keeps the sums of absurd sizes from overflowing. No budget admits them.
	payloadMost = 1 << 40
)

// PayloadDisk bounds what the payload file of an object of size bytes takes on disk: whole
// blocks of 4 KiB, whole records once it has more than one, as ZFS has them, and what the
// file system keeps for the file.
func PayloadDisk(size int64) int64 {
	size = min(max(size, 0), payloadMost)
	if size <= payloadRecord {
		return payloadFile + roundUp(size, payloadBlock)
	}
	return payloadFile + roundUp(size, payloadRecord) + payloadIndirect + size/payloadPointers
}

// PayloadKept is PayloadDisk for a file that was as large as most once. Without compression ZFS keeps the
// record of a file of at most one at the size that it had at most, whatever is cut, and also when it
// was cut to nothing and one byte is written again. A file that had more keeps its records of 128 KiB and
// an indirect block. Measured with OpenZFS 2.2.2: 131584 bytes for a file of 128 KiB cut to a byte.
func PayloadKept(size, most int64) int64 {
	size = min(max(size, 0), payloadMost)
	switch {
	case most > payloadRecord:
		return payloadFile + roundUp(size, payloadRecord) + payloadIndirect + size/payloadPointers
	case size == 0:
		return payloadFile
	}
	return PayloadDisk(max(size, most))
}

// PayloadOf is PayloadDisk for an object: a directory has no payload file. The text of a
// symlink is in the index, and counts as if it were in one.
func PayloadOf(a fsapi.Attr) int64 {
	if a.Kind == fsapi.Directory {
		return 0
	}
	return PayloadDisk(a.Size)
}

// MostPayloadDisk is the most that PayloadKept can say for that many objects with that many
// bytes together. Each may keep a whole record though it was cut to a byte, and a file of a little more
// than one record takes two.
func MostPayloadDisk(objects, bytes int64) int64 {
	return objects*(payloadFile+payloadRecord+payloadIndirect) + 2*bytes + bytes/(payloadRecord/payloadIndirect) + bytes/payloadPointers
}

func roundUp(n, unit int64) int64 { return (n + unit - 1) / unit * unit }

// PayloadUse is a running sum, read in constant time.
func (s *Store) PayloadUse() PayloadUse {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cat.totals.payload
}

// GivesBack is what a cut of the payload of an object to size gives back at least, counted no
// further than enough: the blocks with data in the whole records behind the new end, or all of
// them if nothing remains. ZFS keeps the record that the end is in at its size. The sums tell which
// blocks have data; the disk is not asked, because ZFS says late what became free.
func (s *Store) GivesBack(ctx context.Context, id fsapi.ObjectID, size, enough int64) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.readable(ctx); err != nil {
		return 0, err
	}
	first := uint64(roundUp(size, payloadRecord) / BlockSize)
	stored, err := s.groupsFrom(id, first/GroupBlocks)
	if err != nil {
		return 0, err
	}
	var back int64
	for _, g := range stored {
		if back >= enough {
			break
		}
		recs, err := s.readGroups(id, g, g)
		if err != nil {
			return 0, err
		}
		for i, sum := range recs[g] {
			if g*GroupBlocks+uint64(i) >= first && sum != (blockSum{}) {
				back += BlockSize
			}
		}
	}
	return back, nil
}
