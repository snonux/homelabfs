package logicalview

import (
	"encoding/binary"
	"errors"
	"math/rand/v2"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

func rowID(row byte, n uint64) fsapi.UUID {
	var number [8]byte
	binary.BigEndian.PutUint64(number[:], n)
	id := fsapi.UUID{0: row, 9: row}
	copy(id[10:], number[2:])
	return id
}

// Nodes ask in the order of their rows, and some changes are refused and leave a gap; A's claims are retired in any order. Each question
// about an ID that was entered has the answer of a ledger with an entry for each, and a number that was passed over is known too.
func TestLedgerRowsAgainstSingleEntries(t *testing.T) {
	for seed := range uint64(40) {
		rng := rand.New(rand.NewPCG(seed, 2301))
		limits := Limits{Ledger: 4000, Claims: 8}
		rows, single := newLedger(limits, true), newLedger(limits, false)
		next := [4]uint64{1: 1, 2: 1<<32 - 50, 3: 1<<48 - 450}
		first := next
		entered := 0
		var live []fsapi.UUID
		put := func(id fsapi.UUID, state uint8) {
			rows.put(id, state)
			single.put(id, state)
		}
		for range 400 {
			row := 1 + rng.IntN(3)
			if rng.IntN(8) == 0 {
				next[row]++
				continue
			}
			id := rowID(byte(row), next[row])
			if rows.state(id) != 0 {
				t.Fatalf("seed %d: the next one of row %d is known", seed, row)
			}
			next[row]++
			entered++
			put(id, 2)
			object := fsapi.ObjectID{Home: rowID(9, 1), Allocation: id}
			if maker, known := rows.claimOf(object); !known || maker != id {
				t.Fatalf("seed %d: %v was made by %v, %t", seed, object, maker, known)
			}
			rows.use(object, id)
			for live = append(live, id); len(live) > 6 || len(live) > 0 && rng.IntN(2) == 0; {
				i := rng.IntN(len(live))
				put(live[i], 3)
				live = slices.Delete(live, i, i+1)
			}
		}
		for row := 1; row <= 3; row++ {
			top := first[row]
			for _, id := range single.ids {
				if id.ID[0] == byte(row) {
					top = binary.BigEndian.Uint64(append([]byte{0, 0}, id.ID[10:]...))
				}
			}
			for n := first[row]; n < next[row]+3 && n < 1<<48; n++ {
				id := rowID(byte(row), n)
				want := single.state(id)
				if want == 0 && n < top {
					want = 3
				}
				if got := rows.state(id); got != want {
					t.Fatalf("seed %d: %v is %d, want %d", seed, id, got, want)
				}
			}
		}
		if rows.operations() != entered || rows.tops.Len() > 3 || len(rows.ids) != len(live) || len(rows.objects) != 0 {
			t.Fatalf("seed %d: %d of %d IDs, %d rows, %d of %d live, %d objects", seed, rows.operations(), entered, rows.tops.Len(), len(rows.ids), len(live), len(rows.objects))
		}
		rowsComeBack(t, rows, limits)
	}
}

// rowsComeBack: the state of l makes the same ledger again, and none with a live ID whose claim is lost.
func rowsComeBack(t *testing.T, l ledger, limits Limits) {
	t.Helper()
	var state RecoveryState
	l.export(&state)
	claims := map[fsapi.UUID]Claim{}
	for _, id := range l.ids {
		claims[id.ID] = Claim{}
	}
	again, err := restoreLedger(state, claims, limits, true)
	if err != nil || !slices.Equal(again.ids, l.ids) || !slices.Equal(again.tops.List(), l.tops.List()) || again.entered != 0 {
		t.Fatalf("%v: %d live of %d, %d rows of %d", err, len(again.ids), len(l.ids), again.tops.Len(), l.tops.Len())
	}
	if len(l.ids) > 0 {
		delete(claims, l.ids[0].ID)
		if _, err := restoreLedger(state, claims, limits, true); !errors.Is(err, fsapi.Stale) {
			t.Fatalf("a live ID without its claim: %v", err)
		}
	}
}

// The view of one A ends with its limit of changes, and the next one begins with the rows alone: also where every second change was refused,
// and one that the first A did is known to the next.
func TestTheNextLedgerBeginsWithTheRows(t *testing.T) {
	a := record.NormalAuthority{ManifestSHA256: record.RunsNamelessManifest()}
	c := Config{Authority: a, NamelessEnd: true, Limits: Limits{Ledger: 100, Claims: 8}}
	n := uint64(0)
	for range 5 {
		if err := CheckBaseline(c); err != nil {
			t.Fatal(err)
		}
		l, _, err := baselineBounds(c)
		if err != nil || n > 0 && (l.state(rowID(1, 1)) != 3 || l.state(rowID(1, n)) != 3) || l.state(rowID(1, n+1)) != 0 {
			t.Fatalf("behind %d changes: %v", n, err)
		}
		for range 100 {
			if l.full(100) {
				t.Fatalf("full at %d", n)
			}
			n += 2
			l.put(rowID(1, n), 2)
			l.put(rowID(1, n), 3)
		}
		if !l.full(100) {
			t.Fatal("no end")
		}
		c.Used = l.tops.List()
	}
	// Each launch is a row for good.
	for row := byte(2); len(c.Used) <= 100; row++ {
		c.Used = append(c.Used, rowID(row, 1))
	}
	if err := CheckBaseline(c); !errors.Is(err, fsapi.NoSpace) {
		t.Fatalf("101 rows: %v", err)
	}
}
