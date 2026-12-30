package record

import (
	"encoding/binary"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func manyOperations(n int) []MixedIdentity {
	ids := make([]MixedIdentity, n)
	for i := range ids {
		binary.BigEndian.PutUint64(ids[i].Operation[:], uint64(i+1)) //nolint:gosec // small
		ids[i].Origin = Launch{Node: UUID{byte(i%3 + 1)}, Incarnation: UUID{7}}
	}
	return ids
}

// A start with n operations, more than any list in a frame may have. The frame does not grow.
func startWith(t *testing.T, n int) MixedClosureCheckpoint {
	t.Helper()
	c := startFixture()
	c.Mixed.Identities = manyOperations(n)
	var err error
	if c.Mixed.Start.Operations, err = OperationsOf(c.Mixed.Identities); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestTheOperationsOfAStartAreOutsideItsFrame(t *testing.T) {
	size := 0
	for _, n := range []int{0, 1, 4096, 4097, 100_000} {
		want := startWith(t, n)
		raw, err := EncodeMixedClosureCheckpoint(want)
		if err != nil {
			t.Fatalf("%d operations: %v", n, err)
		}
		if size == 0 {
			size = len(raw)
		}
		if len(raw) != size {
			t.Errorf("%d operations make a frame of %d bytes, none one of %d", n, len(raw), size)
		}
		table, err := EncodeMixedOperations(want.Mixed.Identities)
		if err != nil {
			t.Fatal(err)
		}
		bare, err := DecodeMixedClosureCheckpoint(raw)
		if err != nil || len(bare.Mixed.Identities) != 0 || bare.Mixed.HasOperations() != (n == 0) {
			t.Fatalf("%d operations: decoded %d of them, %v", n, len(bare.Mixed.Identities), err)
		}
		got, err := WithMixedOperations(bare, table)
		if err != nil || !got.Mixed.HasOperations() || len(got.Mixed.Identities) != n || n > 0 && !reflect.DeepEqual(got.Mixed.Identities, want.Mixed.Identities) {
			t.Fatalf("%d operations: %d came back, %v", n, len(got.Mixed.Identities), err)
		}
		a, errA := MixedClosureCheckpointDigest(want)
		b, errB := MixedClosureCheckpointDigest(bare)
		c, errC := MixedClosureCheckpointDigest(got)
		if errA != nil || errB != nil || errC != nil || a != b || b != c {
			t.Errorf("%d operations: the digest depends on whether the table is there: %v %v %v", n, errA, errB, errC)
		}
	}
	if _, err := OperationsOf(make([]MixedIdentity, MaxMixedOperations+1)); err == nil || !strings.Contains(err.Error(), "too many") {
		t.Errorf("a table over the limit: %v", err)
	}
	if _, err := OperationsOf(slices.Repeat(manyOperations(1), 2)); err == nil {
		t.Error("one operation twice has a name")
	}
}

func TestAnotherTableOfOperationsIsRefused(t *testing.T) {
	c := startWith(t, 3)
	table, err := EncodeMixedOperations(c.Mixed.Identities)
	if err != nil {
		t.Fatal(err)
	}
	bare := c
	bare.Mixed.Identities = nil
	for i := range table {
		bad := slices.Clone(table)
		bad[i] ^= 1
		if _, err := WithMixedOperations(bare, bad); err == nil {
			t.Fatalf("byte %d changed: taken", i)
		}
	}
	for name, bad := range map[string][]byte{"none": nil, "a shorter one": table[:len(table)-mixedOperationSize], "a longer one": append(slices.Clone(table), 0)} {
		if _, err := WithMixedOperations(bare, bad); err == nil {
			t.Errorf("%s: taken", name)
		}
	}
	if _, err := WithMixedOperations(c, table); err == nil {
		t.Error("a table for a start that has one")
	}
	if _, err := WithMixedOperations(mixedFixture(), table); err == nil {
		t.Error("a table for a checkpoint that is no start")
	}

	ids := c.Mixed.Identities
	for name, edit := range map[string]func(*MixedChain){
		"one operation less":       func(m *MixedChain) { m.Identities = ids[1:] },
		"another operation":        func(m *MixedChain) { m.Identities = append(manyOperations(2), MixedIdentity{Operation: UUID{9}}) },
		"out of order":             func(m *MixedChain) { m.Identities = []MixedIdentity{ids[1], ids[0], ids[2]} },
		"one twice":                func(m *MixedChain) { m.Identities = []MixedIdentity{ids[0], ids[0], ids[2]} },
		"one without an origin":    func(m *MixedChain) { m.Identities = []MixedIdentity{{Operation: UUID{9}}} },
		"another count":            func(m *MixedChain) { m.Start.Operations.Count++ },
		"operations that are none": func(m *MixedChain) { m.Start.Operations.Count = 0 },
		"another count, no table":  func(m *MixedChain) { m.Identities, m.Start.Operations.Count = nil, MaxMixedOperations+1 },
		"none, and a hash of some": func(m *MixedChain) { m.Identities, m.Start.Operations.Count = nil, 0 },
	} {
		bad := startWith(t, 3)
		edit(&bad.Mixed)
		if _, err := EncodeMixedClosureCheckpoint(bad); err == nil {
			t.Errorf("%s: encoded", name)
		}
		if _, err := MixedClosureCheckpointDigest(bad); err == nil {
			t.Errorf("%s: has a digest", name)
		}
	}

	// A frame that has operations beside their table was made by nobody.
	body, err := marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := mixedEnvelope(body)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeMixedClosureCheckpoint(raw); err == nil {
		t.Error("operations in the frame of a start are read")
	}
}
