package emergency

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"hash/crc32"
	"os"
	"regexp"
	"strconv"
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

// TestGoldenManifest checks every committed fixture against manifest.json:
// the 25 generator vectors and the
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
}

// specTableRow matches one row of the pinned vector table in
// Emergency-format.md (l.1226-1250): | `name` | bytes | `sha256` |.
var specTableRow = regexp.MustCompile("(?m)^\\| `([a-z0-9_]+)` \\| ([0-9]+) \\| `([0-9a-f]{64})` \\|$")

// TestGoldenSpecTable checks every generator fixture against the spec's own
// pinned table, independent of manifest.json, so editing a fixture and the
// manifest together cannot pass.
func TestGoldenSpecTable(t *testing.T) {
	spec, err := os.ReadFile("../../../docs/spec/Emergency-format.md")
	if err != nil {
		t.Fatal(err)
	}
	// Only the 2.0 text: the EM01 addendum below it pins the 2.1 table,
	// checked by TestGolden21SpecTable.
	text, _, _ := strings.Cut(string(spec), "\n## Normal3 composition")
	rows := specTableRow.FindAllStringSubmatch(text, -1)
	if len(rows) != 25 {
		t.Fatalf("spec table has %d vector rows, want 25", len(rows))
	}
	for _, row := range rows {
		want, _ := strconv.Atoi(row[2])
		b := golden(t, row[1])
		sum := sha256.Sum256(b)
		if len(b) != want || hex.EncodeToString(sum[:]) != row[3] {
			t.Errorf("%s: fixture differs from the spec table", row[1])
		}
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
