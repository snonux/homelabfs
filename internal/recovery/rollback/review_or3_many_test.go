package rollback

import (
	"encoding/binary"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// The bound of a disk is 513 authorities, and a plan takes those of three disks together. An attempt that ended between its two stores left its
// authority on one of them only. So three disks, each within its bound, can have more than one rollback ends.
func TestReviewManyThreeDisksWithinTheirBounds(t *testing.T) {
	const ofOneDisk, takeovers = 513, 256
	w := newWorld(t)
	for i := range w.old {
		s := &w.old[i].statement
		for n := len(s.Authorities); n < ofOneDisk; n++ {
			a := w.takenOver(2)
			seed := record.Hash{0xee}
			binary.BigEndian.PutUint16(seed[1:], uint16(n)) //nolint:gosec // 513 at most
			if n > takeovers {
				seed[3] = byte(i + 1) // of an attempt that only this disk knows
			}
			a.FenceLineage = []record.Hash{seed}
			s.Authorities = append(s.Authorities, bytesOf(t, a))
		}
	}
	if _, err := MakePlan(t.Context(), w.etcd, w.input(id(60))); err != nil {
		t.Errorf("each disk has %d authorities: %v", ofOneDisk, err)
	}
}

// A second rollback. The authority that the first one made begins with up to 768 fences, and every takeover of it keeps them and adds some. So the
// predecessors are large, and the order with all of them has a bound of its own. Each disk here has the 513 that it may have, the same ones.
func TestReviewManySecondRollbackFitsAnOrder(t *testing.T) {
	const each = 6 // launches that each takeover excluded
	w := newWorld(t)
	fences := make([]record.Hash, 0, 4096)
	for n := range 768 {
		fences = append(fences, record.Hash{0xaa, byte(n >> 8), byte(n)})
	}
	var raws [][]byte
	for n := 1; n < 513; n++ {
		for k := range each {
			fences = append(fences, record.Hash{0xbb, byte(n >> 8), byte(n), byte(k)})
		}
		a := w.takenOver(2)
		a.FenceLineage = fences
		raws = append(raws, bytesOf(t, a))
	}
	for i := range w.old {
		w.old[i].statement.Authorities = append(w.old[i].statement.Authorities, raws...)
	}
	if _, err := MakePlan(t.Context(), w.etcd, w.input(id(60))); err != nil {
		t.Errorf("%d fences at the end, of 4,032 that a takeover allows: %v", len(fences), err)
	}
}
