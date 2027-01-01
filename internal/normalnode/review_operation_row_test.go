package normalnode

import (
	"encoding/binary"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Two installs in one launch go on in the row, and the numbers of transactions are not those of the changes, where A's ledger would lack them.
func TestReviewOperationRow(t *testing.T) {
	r := newRunWorld(t, 61)
	r.ready()
	s := r.nodes[roleA].r.roles
	names := strings.Fields("one two three four")
	for i := range 3 {
		before, prefix := s.phaseIDs.last, s.phaseIDs.prefix
		if i == 2 {
			r.install()
			r.net.open(roleA, roleB)
			r.net.open(roleA, roleC)
			s = r.nodes[roleA].r.roles
		}
		if out := answered(r, r.rename(uint64(i+1), names[i], names[i+1])); out.State != fsapi.Committed {
			t.Fatalf("%+v", out)
		}
		if s.phaseIDs.last <= before || i > 0 && s.phaseIDs.prefix != prefix || s.ids.last != 0 {
			t.Fatalf("transaction %d: number %d behind %d of the row, and %d of the changes", i, s.phaseIDs.last, before, s.ids.last)
		}
	}
	r.carriersWell()
}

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
