package record

import (
	"crypto/sha256"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// The daemon sends each phase frame in one message of 1 MiB at most (daemoncli, transport.Limits),
// and there is no other way for one. The format would allow more, up to MaxFrame. This is each
// kind with the most that its producers can put in (fsservice's planner, origintxn): the
// fields with a rule of the format are full, and the lists that only a producer bounds have
// more than it makes. So whoever makes one of them longer has to look here.
func TestTheLargestPhaseFrameFitsTheDaemonsMessage(t *testing.T) {
	const message, room = 1 << 20, 4 << 10 // room: more than the envelope of a message
	w := newTxnWorld(t)
	buildTxn(t, w, nil)
	buildFloor(t, w, func(*TxnFloor) {})
	full := w.a
	full.FenceLineage = nil
	for i := range 4096 { // one fence for each authority before
		full.FenceLineage = append(full.FenceLineage, Hash{byte(i >> 8), byte(i), 1})
	}
	hash, err := NormalAuthorityHash(full)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]int{}
	for ref, r := range w.records {
		if ref.Kind < TxnSessionKind || ref.Kind > TxnCompleteKind {
			continue
		}
		r.Payload = fullPhase(t, r.Payload, full, hash)
		raw, err := EncodeNormal(r)
		if err != nil {
			t.Fatalf("%T: %v", r.Payload, err)
		}
		name := fmt.Sprintf("%T", r.Payload)
		if seen[name] = max(seen[name], len(raw)); len(raw) > message-room {
			t.Errorf("%s has %d bytes", name, len(raw))
		}
	}
	t.Log(seen)
	for _, kind := range []string{"Session", "Floor", "Claim", "Bind", "Result", "Affinity", "Begin", "Prepared", "Decision", "Install", "ViewBarrier", "Complete"} {
		if seen["record.Txn"+kind] < 4096*len(Hash{}) {
			t.Errorf("no full %s was measured: %v", kind, seen)
		}
	}
}

func fullPhase(t *testing.T, payload any, a NormalAuthority, hash Hash) any {
	t.Helper()
	const objects = 8 // a rename has at most four: two parents, the object and the one replaced
	v := reflect.New(reflect.TypeOf(payload)).Elem()
	v.Set(reflect.ValueOf(payload))
	h := v.FieldByName("Header").Addr().Interface().(*TxnSlot)
	h.Authority, h.Slot.Authority = a, hash
	if h.Predecessor != nil {
		p := *h.Predecessor
		p.Slot.Authority = hash
		h.Predecessor = &p
	}
	who := Credentials{UID: 1, GID: 1}
	for i := range 1024 {
		who.Groups = append(who.Groups, uint32(i)) //nolint:gosec // small
	}
	if f := v.FieldByName("Credentials"); f.IsValid() {
		f.Set(reflect.ValueOf(who))
	}
	if f := v.FieldByName("Authorizations"); f.IsValid() {
		var all []Authorization
		for i := range objects {
			all = append(all, Authorization{Object: ObjectID{Home: txnV1, Allocation: fixtureUUID(byte(i + 1))}, ObjectRevision: 1, View: txnV1, PolicyRevision: 1, Credentials: who})
		}
		f.Set(reflect.ValueOf(all))
	}
	switch p := v.Addr().Interface().(type) {
	case *TxnFloor:
		one := p.Terminal[0]
		p.Terminal, p.NewFloor = nil, p.PreviousFloor+1024
		for i := range 1024 {
			one.Sequence = uint64(i + 1)
			p.Terminal = append(p.Terminal, one)
		}
	case *TxnClaim:
		var path []string
		for range 64 { // the format bounds a path at 16384 bytes
			path = append(path, strings.Repeat("n", 255))
		}
		p.Original.Source.Components, p.Original.Destination.Components = path, path
		raw, err := marshal(p.Original)
		if err != nil {
			t.Fatal(err)
		}
		p.ID.Digest = sha256.Sum256(raw)
	case *TxnAffinity:
		p.Predecessors = nil
		for i := range 64 {
			p.Predecessors = append(p.Predecessors, Hash{byte(i), 1})
		}
	case *TxnViewBarrier:
		p.Domains = nil
		for i := range 4096 {
			p.Domains = append(p.Domains, TxnDomain{Domain: UUID{1, byte(i >> 8), byte(i)}, Kind: 1, Evidence: Hash{1}})
		}
	case *TxnPrepared:
		for len(p.Redo.Entries) != 0 && len(p.Redo.Entries) < objects {
			e := p.Redo.Entries[0]
			e.Name = strings.Repeat("n", 247) + fmt.Sprintf("%08d", len(p.Redo.Entries))
			p.Redo.Entries = append(p.Redo.Entries, e)
		}
		slices.SortFunc(p.Redo.Entries, func(x, y EntryEdit) int {
			i, _ := sortKey(x)
			j, _ := sortKey(y)
			return slices.Compare(i, j)
		})
		p.RedoSHA256 = redoHash(p.Redo)
	}
	return v.Interface()
}
