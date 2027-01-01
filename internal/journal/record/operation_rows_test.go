package record

import (
	"bytes"
	"encoding/binary"
	"math/rand/v2"
	"slices"
	"testing"
)

func rowed(row byte, n uint64) (id UUID) {
	var number [8]byte
	binary.BigEndian.PutUint64(number[:], n)
	id[0], id[9] = row, row
	copy(id[10:], number[2:])
	return id
}

// Without rows the set is the operations that were added. With rows it has all up to the highest of each row too, and as
// many entries as rows. Its list makes the same set again, in any order, and two lists together make the union.
func TestOperationSets(t *testing.T) {
	for seed := range uint64(30) {
		rng := rand.New(rand.NewPCG(seed, 2302))
		rows, plain := NewOperations(true), NewOperations(false)
		var ids []UUID
		for range 60 {
			id := rowed(byte(1+rng.IntN(4)), 1<<32-10+rng.Uint64N(20))
			ids = append(ids, id)
			rows.Add(id)
			plain.Add(id)
		}
		for row := byte(1); row <= 5; row++ {
			top := UUID{}
			for _, id := range ids {
				if id[0] == row && bytes.Compare(id[:], top[:]) > 0 {
					top = id
				}
			}
			for n := uint64(1<<32 - 12); n < 1<<32+12; n++ {
				id := rowed(row, n)
				if plain.Has(id) != slices.Contains(ids, id) || rows.Has(id) != (bytes.Compare(id[:], top[:]) <= 0) {
					t.Fatalf("seed %d: %x: %t and %t, the highest is %x", seed, id, plain.Has(id), rows.Has(id), top)
				}
			}
		}
		slices.SortFunc(ids, func(a, b UUID) int { return bytes.Compare(a[:], b[:]) })
		ids = slices.Compact(ids)
		named := make([]MixedIdentity, len(ids))
		for i, id := range ids {
			named[i] = MixedIdentity{Operation: id, Origin: Launch{Node: rowed(9, 1), Incarnation: id}}
		}
		highest := HighestOfRows(named)
		if !slices.Equal(plain.List(), ids) || rows.Len() != len(rows.List()) || rows.Len() > 4 || len(highest) != rows.Len() {
			t.Fatalf("seed %d: %d of %d, %d rows, %d named", seed, plain.Len(), len(ids), rows.Len(), len(highest))
		}
		again := NewOperations(true)
		for i, id := range rows.List() {
			again.Add(id)
			if highest[i].Operation != id || highest[i].Origin.Incarnation != id {
				t.Fatalf("seed %d: a start names %x of %x, and the set %x", seed, highest[i].Operation, highest[i].Origin.Incarnation, id)
			}
		}
		if !slices.Equal(again.List(), rows.List()) {
			t.Fatalf("seed %d: another set", seed)
		}
	}
	if HighestOfRows(nil) != nil {
		t.Error("rows of nothing")
	}
}
