package survey

import (
	"reflect"
	"testing"
)

// Pair seals both reports over one reading of the journals (task ad5). Each has to be the one that its set gives alone.
func TestAPairIsTwoSealsOfTheSameJournals(t *testing.T) {
	made := 0
	for seed := range uint64(60) {
		h := threeNodes(t, seed)
		for range 1 + h.r.IntN(4) {
			h.write(h.r.IntN(nO), h.r.IntN(5) > 0, 5)
		}
		disks, sets := map[int]Disk{}, map[int]Set{}
		for n := nB; n <= nC; n++ {
			disks[n], sets[n] = h.sealedDisk(n)
		}
		at := h.behindS2(nB, nC, disks)
		pair, reports, err := Pair(h.auth, at, sets[nB], sets[nC], h.saidBy(h.behindS2(nC, nB, disks), sets[nB]))
		if err != nil {
			continue
		}
		made++
		for i, d := range pair {
			s := sets[nB]
			if d.Reporter != s.Reporter() {
				s = sets[nC]
			}
			alone, err := s.Confirm(h.auth, d)
			if err != nil || !reflect.DeepEqual(alone, reports[i]) {
				t.Fatalf("seed %d: node %s alone, %v:\n%+v\nin the pair:\n%+v", seed, d.Reporter.Node, err, alone, reports[i])
			}
		}
	}
	if made < 20 {
		t.Fatalf("only %d pairs", made)
	}
}
