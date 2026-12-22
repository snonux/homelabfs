package apply

import (
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/storage"
)

// TestSuffixPlan (S6b commit 4, plan section 1): the suffix plan holds
// only applied ops. It covers X, Truncates, Creates, Reclaims, duplicates
// the redo skips (an operation of the kept prefix, and one repeated in
// the suffix), objects of another home, the end mark, and an identity
// reused with another effect. Mutant M-l (a skipped duplicate Truncate
// counted) fails the truncates check.
func TestSuffixPlan(t *testing.T) {
	vol := testUUID(1)
	obj := func(n byte) fsapi.ObjectID { return fsapi.ObjectID{Home: vol, Allocation: testUUID(n)} }
	foreign := fsapi.ObjectID{Home: testUUID(2), Allocation: testUUID(40)}
	x, y, z, w := obj(20), obj(21), obj(22), obj(23)
	op := func(n byte) fsapi.UUID { return testUUID(100 + n) }
	id := func(n byte) [32]byte { return [32]byte{n} }
	frames := []planFrame{
		{sequence: 10, operation: op(1), identity: id(1), effect: payloadEffect{kind: storage.Write, object: x}},
		{sequence: 11, operation: op(2), identity: id(2), effect: payloadEffect{kind: storage.Truncate, object: x, size: 100}},
		{sequence: 12, operation: op(9), identity: id(9), effect: payloadEffect{kind: storage.Truncate, object: x, size: 5}}, // kept prefix: skipped
		{sequence: 13, operation: op(3), identity: id(3), effect: payloadEffect{kind: storage.Create, object: y}},
		{sequence: 14, operation: op(4), identity: id(4), effect: payloadEffect{kind: storage.Write, object: y}},
		{sequence: 15, operation: op(2), identity: id(2), effect: payloadEffect{kind: storage.Truncate, object: x, size: 100}}, // repeated in the suffix: skipped
		{sequence: 16, operation: op(5), identity: id(5), effect: payloadEffect{kind: storage.Reclaim, object: z}},
		{sequence: 17, operation: op(6), identity: id(6), effect: payloadEffect{kind: storage.Write, object: foreign}},
		{sequence: 18, operation: op(7), identity: id(7)}, // no payload effect
		{sequence: 19, operation: op(8), identity: id(8), effect: payloadEffect{kind: storage.Truncate, object: w, size: 7}},
		{sequence: 20, operation: op(10), identity: id(10), effect: payloadEffect{kind: storage.Truncate, object: x, size: 0}},
	}
	seen := map[fsapi.UUID][32]byte{op(9): id(9)}
	end := storage.RedoEnd{Sequence: 20, Frame: [32]byte{7}, Chain: [32]byte{6}}
	plan, err := buildPlan(frames, seen, vol, end)
	if err != nil {
		t.Fatal(err)
	}
	if len(seen) != 1 {
		t.Fatal("buildPlan changed the caller's seen set")
	}
	if plan.End != end || plan.Frames != len(frames) {
		t.Fatalf("end %+v frames %d", plan.End, plan.Frames)
	}
	if len(plan.Objects) != 4 || plan.Objects[foreign] != nil {
		t.Fatalf("X = %v, want x, y, z, w", plan.Objects)
	}
	px := plan.Objects[x]
	if !slices.Equal(px.Truncates, []storage.PlanTruncate{{Op: 11, Size: 100}, {Op: 20, Size: 0}}) || px.Create != -1 || px.Reclaim != -1 {
		t.Fatalf("x: %+v (duplicates must not count)", px)
	}
	if py := plan.Objects[y]; py.Create != 13 || py.Reclaim != -1 || len(py.Truncates) != 0 {
		t.Fatalf("y: %+v", py)
	}
	if pz := plan.Objects[z]; pz.Reclaim != 16 || pz.Create != -1 {
		t.Fatalf("z: %+v", pz)
	}
	if pw := plan.Objects[w]; len(pw.Truncates) != 1 || pw.Truncates[0].Size != 7 {
		t.Fatalf("w: %+v", pw)
	}
	// Negative: an operation identity reused with another effect.
	bad := append(slices.Clone(frames), planFrame{sequence: 21, operation: op(1), identity: id(99)})
	if _, err = buildPlan(bad, seen, vol, end); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("identity reuse: %v", err)
	}
	// No suffix: an empty plan.
	if p, err := buildPlan(nil, seen, vol, storage.RedoEnd{}); err != nil || p.Frames != 0 || len(p.Objects) != 0 {
		t.Fatalf("empty: %+v %v", p, err)
	}
}

func testUUID(n byte) fsapi.UUID {
	var id fsapi.UUID
	id[15] = n
	id[6], id[8] = 0x40, 0x80
	return id
}
