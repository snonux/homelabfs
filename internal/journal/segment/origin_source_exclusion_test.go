package segment

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"hash/crc32"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

func attestationFixture() ExclusionAttestation {
	return ExclusionAttestation{
		Cluster:     id(1),
		Old:         record.Launch{Node: id(5), Incarnation: id(8)},
		Successor:   record.Launch{Node: id(5), Incarnation: id(10)},
		Boot:        id(11),
		LocalCache:  CacheUnmounted,
		Clients:     ClientsNativeFence,
		Revocations: []record.Launch{{Node: id(20), Incarnation: id(21)}, {Node: id(30), Incarnation: id(31)}},
	}
}

func TestExclusionAttestationRoundTripAndHash(t *testing.T) {
	a := attestationFixture()
	b, err := EncodeExclusionAttestation(a)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(b, []byte("HFSNEXA\x00")) {
		t.Fatalf("magic %q", b[:8])
	}
	got, err := DecodeExclusionAttestation(b)
	if err != nil {
		t.Fatal(err)
	}
	again, err := EncodeExclusionAttestation(got)
	if err != nil || !bytes.Equal(again, b) {
		t.Fatalf("not canonical: %v", err)
	}
	h, err := ExclusionAttestationHash(a)
	if err != nil {
		t.Fatal(err)
	}
	if h != record.Hash(sha256.Sum256(b)) {
		t.Fatal("hash is not SHA-256 of the exact encoding")
	}
	a.Boot = id(12)
	if h2, _ := ExclusionAttestationHash(a); h2 == h {
		t.Fatal("hash ignores the boot identity")
	}
}

func TestExclusionAttestationRejectsUnprovenFacts(t *testing.T) {
	cases := map[string]struct {
		mutate func(*ExclusionAttestation)
		want   string
	}{
		"same launch":       {func(a *ExclusionAttestation) { a.Successor = a.Old }, "successor"},
		"other node":        {func(a *ExclusionAttestation) { a.Successor.Node = id(6) }, "successor"},
		"zero boot":         {func(a *ExclusionAttestation) { a.Boot = record.UUID{} }, "boot"},
		"zero cluster":      {func(a *ExclusionAttestation) { a.Cluster = record.UUID{} }, "cluster"},
		"no cache proof":    {func(a *ExclusionAttestation) { a.LocalCache = 0 }, "cache"},
		"bad cache proof":   {func(a *ExclusionAttestation) { a.LocalCache = 3 }, "cache"},
		"no client proof":   {func(a *ExclusionAttestation) { a.Clients = 0 }, "client"},
		"bad client proof":  {func(a *ExclusionAttestation) { a.Clients = 4 }, "client"},
		"no revocation":     {func(a *ExclusionAttestation) { a.Revocations = nil }, "revocation"},
		"unsorted":          {func(a *ExclusionAttestation) { r := a.Revocations; r[0], r[1] = r[1], r[0] }, "revocation"},
		"duplicate":         {func(a *ExclusionAttestation) { a.Revocations[1] = a.Revocations[0] }, "revocation"},
		"self revocation":   {func(a *ExclusionAttestation) { a.Revocations[0] = a.Successor }, "revocation"},
		"zero peer":         {func(a *ExclusionAttestation) { a.Revocations[0] = record.Launch{} }, "revocation"},
		"too many revokers": {func(a *ExclusionAttestation) { a.Revocations = manyLaunches(MaxExclusionRevocations + 1) }, "revocation"},
	}
	for name, c := range cases {
		a := attestationFixture()
		c.mutate(&a)
		_, err := EncodeExclusionAttestation(a)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err %v, want %q", name, err, c.want)
		}
	}
	if _, err := EncodeExclusionAttestation(func() ExclusionAttestation {
		a := attestationFixture()
		a.Revocations = manyLaunches(MaxExclusionRevocations)
		return a
	}()); err != nil {
		t.Fatalf("maximum revocations rejected: %v", err)
	}
}

func TestExclusionAttestationDecodeRejectsBadBytes(t *testing.T) {
	good, err := EncodeExclusionAttestation(attestationFixture())
	if err != nil {
		t.Fatal(err)
	}
	reseal := func(b []byte) []byte {
		binary.BigEndian.PutUint32(b[len(b)-4:], crc32.Checksum(b[:len(b)-4], crc32.MakeTable(crc32.Castagnoli)))
		return b
	}
	cases := map[string]func([]byte) []byte{
		"short":    func(b []byte) []byte { return b[:20] },
		"truncate": func(b []byte) []byte { return b[:len(b)-1] },
		"trailing": func(b []byte) []byte { return append(b, 0) },
		"crc":      func(b []byte) []byte { b[30] ^= 1; return b },
		"magic":    func(b []byte) []byte { b[0] = 'X'; return reseal(b) },
		"version":  func(b []byte) []byte { b[9] = 2; return reseal(b) },
		"reserved": func(b []byte) []byte { b[15] = 1; return reseal(b) },
		"length":   func(b []byte) []byte { b[19]++; return reseal(b) },
		"count":    func(b []byte) []byte { b[len(b)-4-64-1]++; return reseal(b) },
		"fact":     func(b []byte) []byte { b[len(b)-4-64-3] = 9; return reseal(b) },
	}
	for name, mutate := range cases {
		b := mutate(append([]byte(nil), good...))
		if _, err := DecodeExclusionAttestation(b); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func manyLaunches(n int) []record.Launch {
	out := make([]record.Launch, n)
	for i := range out {
		var node record.UUID
		binary.BigEndian.PutUint32(node[12:], uint32(i+100))
		out[i] = record.Launch{Node: node, Incarnation: id(77)}
	}
	return out
}

// exclusionGolden is attestationFixture assembled by hand from the layout in
// docs/spec/Takeover.md ("Exclusion attestation encoding"); only the CRC32C
// was computed separately (Python, polynomial 0x82F63B78).
var exclusionGolden = strings.Join([]string{
	"4846534e45584100", "0001", "0000", "00000000", "000000c0", "000000a4", // header
	"01000000000000000000000000000001",                                     // cluster
	"05000000000000000000000000000005", "08000000000000000000000000000008", // old launch
	"05000000000000000000000000000005", "0a00000000000000000000000000000a", // successor launch
	"0b00000000000000000000000000000b", // boot identity
	"02", "03", "0002",                 // local cache, clients, revocation count
	"14000000000000000000000000000014", "15000000000000000000000000000015", // revocation 1
	"1e00000000000000000000000000001e", "1f00000000000000000000000000001f", // revocation 2
	"0e22f801", // CRC32C
}, "")

func TestExclusionAttestationGoldenVector(t *testing.T) {
	want, err := hex.DecodeString(exclusionGolden)
	if err != nil {
		t.Fatal(err)
	}
	got, err := EncodeExclusionAttestation(attestationFixture())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("encoding\n got %x\nwant %x", got, want)
	}
	a, err := DecodeExclusionAttestation(want)
	if err != nil {
		t.Fatal(err)
	}
	fixture := attestationFixture()
	if a.Cluster != fixture.Cluster || a.Old != fixture.Old || a.Successor != fixture.Successor || a.Boot != fixture.Boot ||
		a.LocalCache != fixture.LocalCache || a.Clients != fixture.Clients || len(a.Revocations) != 2 ||
		a.Revocations[0] != fixture.Revocations[0] || a.Revocations[1] != fixture.Revocations[1] {
		t.Fatalf("decoded %+v", a)
	}
}
