package normalnode

import (
	"encoding/binary"
	"testing"
)

// Review attack: st_ino is the XOR of both halves of an object's ID, and the objects of a launch differ in six bytes only.
func TestReviewOperationRowFileIDs(t *testing.T) {
	seen := map[uint64]bool{}
	for range 64 {
		var row operationIDs
		for range 4000 {
			id, err := row.next()
			if err != nil {
				t.Fatal(err)
			}
			ino := binary.BigEndian.Uint64(id[:8]) ^ binary.BigEndian.Uint64(id[8:])
			if seen[ino] {
				t.Fatalf("%v: inode %d twice", id, ino)
			}
			seen[ino] = true
		}
	}
}
