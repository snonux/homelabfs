package emergency

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"hash/crc32"
	"os"
	"strings"
	"testing"
)

type vectorInfo struct {
	Bytes  int    `json:"bytes"`
	SHA256 string `json:"sha256"`
}

func loadManifest(t *testing.T) map[string]vectorInfo {
	t.Helper()
	raw, err := os.ReadFile("testdata/manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var manifest map[string]vectorInfo
	if err = json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	return manifest
}

func golden(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + name + ".hex")
	if err != nil {
		t.Fatal(err)
	}
	b, err := hex.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestGoldenManifest pins every committed vector's length and digest: the
// 25 normative generator vectors (Emergency-format.md l.1226-1250) and the
// two Approval fixtures.
func TestGoldenManifest(t *testing.T) {
	manifest := loadManifest(t)
	if len(manifest) != 27 {
		t.Fatalf("manifest has %d vectors, want 25 generator + 2 approval", len(manifest))
	}
	for name, info := range manifest {
		b := golden(t, name)
		sum := sha256.Sum256(b)
		if len(b) != info.Bytes || hex.EncodeToString(sum[:]) != info.SHA256 {
			t.Errorf("%s: fixture bytes do not match manifest", name)
		}
	}
	// Spot-check against the spec table itself, not only the manifest.
	if loadManifest(t)["emergency_object"].SHA256 !=
		"d3e0c5b50af57b0713658c1bd2a1aaee8ac432c54c17c00398318aac4fb1b672" {
		t.Fatal("emergency_object digest differs from Emergency-format.md l.1227")
	}
}

func TestCRC32CCheckValue(t *testing.T) {
	if crc32.Checksum([]byte("123456789"), crc32.MakeTable(crc32.Castagnoli)) != 0xe3069283 {
		t.Fatal("CRC32C check value")
	}
}

// TestGoldenEnvelope decodes the generator's kind-1 object and re-encodes
// its payload to the byte-identical envelope.
func TestGoldenEnvelope(t *testing.T) {
	raw := golden(t, "emergency_object")
	obj, err := DecodeObject(raw)
	if err != nil {
		t.Fatal(err)
	}
	if obj.Kind != KindEmergencyAuthority || len(obj.Payload) != len(raw)-ObjectOverhead {
		t.Fatalf("decoded kind %d payload %d", obj.Kind, len(obj.Payload))
	}
	back, err := EncodeObject(obj.Kind, obj.Payload)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(back, raw) {
		t.Fatalf("envelope mismatch\nwant %x\ngot  %x", raw, back)
	}
}

// TestGoldenObjectRef checks that the ObjectRef the generator embeds in the
// tag-2 AuthorityRef (tag u8 || volume uuid || ObjectRef) is RefOf the object.
func TestGoldenObjectRef(t *testing.T) {
	ref, err := RefOf(golden(t, "emergency_object"))
	if err != nil {
		t.Fatal(err)
	}
	authority := golden(t, "emergency_authority")
	embedded := authority[1+16:]
	if !bytes.Equal(ref.Encode(), embedded) {
		t.Fatalf("ObjectRef mismatch\nwant %x\ngot  %x", embedded, ref.Encode())
	}
	back, err := DecodeObjectRef(embedded)
	if err != nil || back != ref {
		t.Fatalf("decode ObjectRef: %v", err)
	}
}

func fixtureApproval() Approval {
	var a Approval
	a.Registry = fill(0x70)
	a.Cluster = fill(1)
	a.Transition = fill(3)
	a.Plan = ObjectRef{Kind: KindPlan, Length: 24}
	for i := range a.Plan.SHA256 {
		a.Plan.SHA256[i] = 0xa2
	}
	a.Action = ActionActivate
	a.Approver = Principal{Realm: fill(1), Subject: []byte("u")}
	a.AdminHost, a.AdminBoot = fill(0x5a), fill(0x5b)
	a.UID = 1000
	a.Connection = fill(0x5c)
	for i := range a.PolicySHA256 {
		a.PolicySHA256[i] = 0xb1
	}
	a.Nonce = fill(0x5d)
	a.NotBefore = Time{Seconds: 1700000000}
	a.NotAfter = Time{Seconds: 1700000600, Nanoseconds: 500000000}
	a.AuditOrdinal = 1
	a.KeyID = fill(0x5e)
	for i := range a.Signature {
		a.Signature[i] = 0x5f
	}
	return a
}

func fill(b byte) UUID {
	var u UUID
	for i := range u {
		u[i] = b
	}
	return u
}

func TestGoldenApproval(t *testing.T) {
	a := fixtureApproval()
	payload, err := EncodeApproval(a)
	if err != nil {
		t.Fatal(err)
	}
	if want := golden(t, "approval_payload"); !bytes.Equal(payload, want) {
		t.Fatalf("approval payload mismatch\nwant %x\ngot  %x", want, payload)
	}
	object, err := EncodeApprovalObject(a)
	if err != nil {
		t.Fatal(err)
	}
	want := golden(t, "approval_object")
	if !bytes.Equal(object, want) {
		t.Fatalf("approval object mismatch\nwant %x\ngot  %x", want, object)
	}
	back, err := DecodeApprovalObject(want)
	if err != nil {
		t.Fatal(err)
	}
	again, err := EncodeApprovalObject(back)
	if err != nil || !bytes.Equal(again, want) {
		t.Fatalf("approval round trip: %v", err)
	}
}
