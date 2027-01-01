package logicalview

import (
	"encoding/binary"
	"encoding/json"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// The three maps that the ledger replaced (task 9d5, slice 6c3) are the model: after any
// steps it knows the same, in ascending order, and nothing ever left it.
func TestLedgerAgainstTheOldMaps(t *testing.T) {
	for seed := range uint64(20) {
		rng := rand.New(rand.NewPCG(seed, 97))
		var l ledger
		ids, used, owners := map[fsapi.UUID]uint8{}, map[fsapi.ObjectID]bool{}, map[fsapi.ObjectID]fsapi.UUID{}
		id := func() (u fsapi.UUID) {
			u[rng.IntN(2)*15] = byte(1 + rng.IntN(60))
			return u
		}
		for range 600 {
			claim, object := id(), fsapi.ObjectID{Home: id(), Allocation: id()}
			if rng.IntN(3) > 0 {
				state := uint8(1 + rng.IntN(3))
				l.put(claim, state)
				ids[claim] = max(ids[claim], state)
			} else if !used[object] {
				if rng.IntN(4) == 0 {
					claim = fsapi.UUID{} // of the baseline
				}
				l.use(object, claim)
				if used[object] = true; claim.Valid() {
					owners[object] = claim
				}
			} else {
				l.use(object, claim) // changes nothing
			}
			if owner, ok := l.claimOf(object); l.state(claim) != ids[claim] || ok != used[object] || owner != owners[object] {
				t.Fatalf("seed %d: %v is %d, want %d; %v", seed, claim, l.state(claim), ids[claim], object)
			}
		}
		var state RecoveryState
		l.export(&state)
		if len(state.Identities) != len(ids) || len(state.Used) != len(used) || len(state.Allocations) != len(owners) {
			t.Fatalf("seed %d: %d, %d and %d entries", seed, len(state.Identities), len(state.Used), len(state.Allocations))
		}
		if !slices.IsSortedFunc(state.Identities, func(a, b RecoveryIdentity) int { return compareID(a.ID, b.ID) }) ||
			!slices.IsSortedFunc(state.Used, compareObject) ||
			!slices.IsSortedFunc(state.Allocations, func(a, b RecoveryAllocation) int { return compareObject(a.Object, b.Object) }) {
			t.Fatalf("seed %d: not in order", seed)
		}
	}
}

// A full permanent ledger of the daemon's size stays inside the bytes that reserve and
// recoveryLimit count for it, also with IDs whose JSON is the longest. The log has the
// time of an entry and of the copy that a checkpoint takes under A's stream lock.
func TestLedgerFitsItsRoom(t *testing.T) {
	const limit = 32768
	l := newLedger(Limits{Ledger: limit}, false)
	long := func(n uint64) (u fsapi.UUID) {
		for i := range u {
			u[i] = 0xff
		}
		n *= 0x9e3779b97f4a7c15 // spread, so that entries go in everywhere
		binary.BigEndian.PutUint64(u[:], n)
		for i := range 8 {
			u[8+i] |= 0x80
		}
		return u
	}
	room := cap(l.ids) + cap(l.objects)
	start := time.Now()
	for n := range uint64(limit) {
		if l.full(limit) {
			t.Fatalf("full at %d", n)
		}
		l.put(long(n+1), 3)
		l.use(fsapi.ObjectID{Home: long(0), Allocation: long(n + 1)}, long(n+1))
	}
	entry := time.Since(start) / limit
	if !l.full(limit) || len(l.ids) != limit || len(l.objects) != limit || cap(l.ids)+cap(l.objects) != room {
		t.Fatalf("%d IDs and %d objects, room %d of %d", len(l.ids), len(l.objects), cap(l.ids)+cap(l.objects), room)
	}
	start = time.Now()
	var state RecoveryState
	l.export(&state)
	t.Logf("an entry took %v, the copy of a full ledger %v", entry, time.Since(start))
	size := 0
	for _, v := range []any{state.Identities, state.Allocations, state.Used} {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		size += len(raw)
	}
	t.Logf("%d bytes of JSON per ID and object", size/limit)
	without, with := Store{}, Store{config: Config{Limits: Limits{Ledger: limit}}}
	if room := with.recoveryLimit() - without.recoveryLimit(); room < int64(size) {
		t.Fatalf("a recovery may have %d bytes more, the ledger needs %d", room, size)
	}
	if size > limit*ledgerJSONBytes || ledgerJSONBytes+ledgerBytes+ledgerCopyBytes > 4*(ledgerBytes+ledgerCopyBytes) {
		t.Fatal("the recovery reserve is too small")
	}
}
