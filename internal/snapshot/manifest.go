package snapshot

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
)

// Schemas and bounds of the recovery-set documents.
const (
	RecoverySetSchema = "homelabfs.recovery-set/1"
	SealSchema        = "homelabfs.recovery-set-seal/1"
	InventorySchema   = "homelabfs.recovery-inventory/1"
	MaxRecoverySet    = 4 << 20
	maxInventory      = 64 << 10
)

// ManifestSections are the completeness sections of Backup-policy.md
// "Manifest completeness and trust". The manifest carries each as one
// non-null JSON object whose inner schema belongs to the manifest adapter
// (decided 2026-12-13 under the owner's delegation; the owner may override).
var ManifestSections = []string{"cluster", "control", "history", "keys", "oracle", "provenance", "transactions"}

// RecoverySet is the immutable homelabfs.recovery-set/1 manifest. Barrier
// is the lowercase hex of the RELEASED record's encoded NormalRef and Cuts
// the lowercase hex of each encoded NormalCut of the CUT record, sorted
// (decided 2026-12-13 under the owner's delegation): equality with the
// records is then a byte comparison. Its SHA-256 is the set digest.
type RecoverySet struct {
	Schema           string                     `json:"schema"`
	Set              string                     `json:"set"`
	Barrier          string                     `json:"barrier"`
	CheckpointSHA256 string                     `json:"checkpoint_sha256"`
	Cuts             []string                   `json:"cuts"`
	AllowlistSHA256  string                     `json:"allowlist_sha256"`
	PlanSHA256       string                     `json:"plan_sha256"`
	Coordination     Coordination               `json:"coordination"`
	Storage          []StorageEntry             `json:"storage"`
	Sections         map[string]json.RawMessage `json:"sections"`
}

// Coordination binds the test-etcd logical snapshot.
type Coordination struct {
	Revision string `json:"revision"`
	Format   string `json:"format"`
	SHA256   string `json:"sha256"`
	Length   string `json:"length"`
}

// StorageEntry is one storage component, one per allowlist entry. Its
// canonical bytes hash to the hold-ack's entry_sha256.
type StorageEntry struct {
	Node            string         `json:"node"`
	Host            string         `json:"host"`
	Role            string         `json:"role"`
	Volume          *string        `json:"volume"`
	Dataset         string         `json:"dataset"`
	DatasetGUID     string         `json:"dataset_guid"`
	Snapshot        string         `json:"snapshot"`
	SnapshotGUID    string         `json:"snapshot_guid"`
	CreateTXG       string         `json:"createtxg"`
	HoldTag         string         `json:"hold_tag"`
	Children        []StorageChild `json:"children"`
	EncryptionRoot  string         `json:"encryption_root"`
	KeyID           string         `json:"key_id"`
	ReferencedBytes string         `json:"referenced_bytes"`
	WrittenBytes    string         `json:"written_bytes"`
}

// StorageChild is one descendant of a volume-parent component.
type StorageChild struct {
	Dataset      string `json:"dataset"`
	DatasetGUID  string `json:"dataset_guid"`
	SnapshotGUID string `json:"snapshot_guid"`
}

// Seal is homelabfs.recovery-set-seal/1. Signer is the lowercase hex
// SHA-256 of the raw Ed25519 public key (decided 2026-12-13 under the
// owner's delegation).
type Seal struct {
	Schema    string `json:"schema"`
	SetSHA256 string `json:"set_sha256"`
	Signer    string `json:"signer"`
	Algorithm string `json:"algorithm"`
	Signature string `json:"signature"`
}

// InventoryRecord is one homelabfs.recovery-inventory/1 record.
type InventoryRecord struct {
	Schema         string  `json:"schema"`
	Sequence       string  `json:"sequence"`
	PreviousSHA256 *string `json:"previous_sha256"`
	Set            string  `json:"set"`
	Component      string  `json:"component"`
	State          string  `json:"state"`
	Destination    string  `json:"destination"`
	StreamSHA256   string  `json:"stream_sha256"`
	Length         string  `json:"length"`
	Time           string  `json:"time"`
}

// Inventory states.
var InventoryStates = []string{"CAPTURED", "TRANSFERRING", "RECEIVED_VERIFIED", "FAILED", "PRUNED"}

var storageRoles = []string{"data", "journal", "control", "volume-parent"}

// EncodeRecoverySet normalizes, validates and returns canonical bytes.
func EncodeRecoverySet(m RecoverySet) ([]byte, error) {
	slices.Sort(m.Cuts)
	if m.Storage != nil {
		m.Storage = slices.Clone(m.Storage)
		slices.SortFunc(m.Storage, func(a, b StorageEntry) int { return strings.Compare(a.Node+"/"+a.Dataset, b.Node+"/"+b.Dataset) })
	}
	if err := validateRecoverySet(m); err != nil {
		return nil, err
	}
	b, err := canonical(m)
	if err == nil && len(b) > MaxRecoverySet {
		err = bad("recovery set above 4 MiB")
	}
	return b, err
}

// DecodeRecoverySet accepts only exact canonical manifest bytes.
func DecodeRecoverySet(b []byte) (RecoverySet, error) {
	var m RecoverySet
	if len(b) > MaxRecoverySet {
		return m, bad("recovery set above 4 MiB")
	}
	if err := strictDecode(b, &m); err != nil {
		return RecoverySet{}, err
	}
	again, err := EncodeRecoverySet(m)
	if err != nil {
		return RecoverySet{}, err
	}
	if !bytes.Equal(again, b) {
		return RecoverySet{}, bad("noncanonical recovery set")
	}
	return m, nil
}

func validateRecoverySet(m RecoverySet) error {
	if m.Schema != RecoverySetSchema {
		return bad("recovery set schema %q", m.Schema)
	}
	err := firstErr(checkUUID(m.Set), checkHash(m.CheckpointSHA256), checkHash(m.AllowlistSHA256), checkHash(m.PlanSHA256),
		checkHexRef(m.Barrier), validateCoordination(m.Coordination), validateSections(m.Sections))
	if err != nil {
		return err
	}
	if len(m.Cuts) == 0 || len(m.Cuts) > MaxCuts || len(m.Storage) == 0 || len(m.Storage) > MaxAcks {
		return bad("recovery set cut/storage count")
	}
	for i, c := range m.Cuts {
		raw, err := hex.DecodeString(c)
		if err != nil || hex.EncodeToString(raw) != c {
			return bad("cut hex")
		}
		if _, err := decodeCut(raw); err != nil {
			return err
		}
		if i > 0 && m.Cuts[i-1] == c {
			return bad("duplicate cut")
		}
	}
	for i, e := range m.Storage {
		if err := validateStorage(e); err != nil {
			return err
		}
		if i > 0 && m.Storage[i-1].Node == e.Node && m.Storage[i-1].Dataset == e.Dataset {
			return bad("duplicate storage entry")
		}
	}
	return nil
}

func checkHexRef(s string) error {
	raw, err := hex.DecodeString(s)
	if err != nil || hex.EncodeToString(raw) != s {
		return bad("barrier ref hex")
	}
	_, err = decodeRef(raw, barrierKinds)
	return err
}

func validateCoordination(c Coordination) error {
	if c.Format == "" || len(c.Format) > 255 {
		return bad("coordination format")
	}
	return firstErr(checkU64(c.Revision), checkHash(c.SHA256), checkU64(c.Length))
}

func validateSections(s map[string]json.RawMessage) error {
	if len(s) != len(ManifestSections) {
		return bad("manifest sections: want exactly %v", ManifestSections)
	}
	for _, name := range ManifestSections {
		raw, ok := s[name]
		if !ok || len(raw) == 0 || raw[0] != '{' {
			return bad("manifest section %q missing or not an object", name)
		}
	}
	return nil
}

func validateStorage(e StorageEntry) error {
	if !slices.Contains(storageRoles, e.Role) {
		return bad("storage role %q", e.Role)
	}
	if (e.Volume == nil) != (e.Role == "control") {
		return bad("storage volume is null exactly for control")
	}
	if e.Volume != nil {
		if err := checkUUID(*e.Volume); err != nil {
			return err
		}
	}
	err := firstErr(checkUUID(e.Node), checkBounded(255)(e.Host), checkDataset(e.Dataset), checkU64(e.DatasetGUID),
		checkU64(e.SnapshotGUID), checkU64(e.CreateTXG), checkBounded(255)(e.HoldTag), checkBounded(255)(e.EncryptionRoot),
		checkBounded(255)(e.KeyID), checkU64(e.ReferencedBytes), checkU64(e.WrittenBytes))
	if err != nil {
		return err
	}
	if e.Snapshot != e.Dataset+"@"+e.HoldTag {
		return bad("storage snapshot is not dataset@hold_tag")
	}
	if (len(e.Children) > 0) != (e.Role == "volume-parent") || e.Children == nil {
		return bad("storage children are non-empty exactly for volume-parent (and never null)")
	}
	for i, c := range e.Children {
		if err := firstErr(checkDataset(c.Dataset), checkU64(c.DatasetGUID), checkU64(c.SnapshotGUID)); err != nil {
			return err
		}
		if i > 0 && e.Children[i-1].Dataset >= c.Dataset {
			return bad("storage children unsorted or duplicate")
		}
	}
	return nil
}

// EncodeStorageEntry validates the entry and returns its canonical bytes.
func EncodeStorageEntry(e StorageEntry) ([]byte, error) {
	if err := validateStorage(e); err != nil {
		return nil, err
	}
	return canonical(e)
}

// DecodeStorageEntry accepts only exact canonical entry bytes.
func DecodeStorageEntry(b []byte) (StorageEntry, error) {
	var e StorageEntry
	if err := strictDecode(b, &e); err != nil {
		return StorageEntry{}, err
	}
	again, err := EncodeStorageEntry(e)
	if err != nil {
		return StorageEntry{}, err
	}
	if !bytes.Equal(again, b) {
		return StorageEntry{}, bad("noncanonical storage entry")
	}
	return e, nil
}

// StorageEntryDigest is the SHA-256 of the entry's canonical bytes, the
// value a hold-ack carries as entry_sha256.
func StorageEntryDigest(e StorageEntry) ([32]byte, error) {
	b, err := EncodeStorageEntry(e)
	if err != nil {
		return [32]byte{}, err
	}
	return sha256.Sum256(b), nil
}

// SignerFingerprint is the seal signer of an Ed25519 public key.
func SignerFingerprint(pub ed25519.PublicKey) string {
	d := sha256.Sum256(pub)
	return hex.EncodeToString(d[:])
}

// EncodeSeal validates the seal's shape and returns canonical bytes.
func EncodeSeal(s Seal) ([]byte, error) {
	if s.Schema != SealSchema || s.Algorithm != "ed25519" {
		return nil, bad("seal schema/algorithm")
	}
	if err := firstErr(checkHash(s.SetSHA256), checkHash(s.Signer)); err != nil {
		return nil, err
	}
	if sig, err := hex.DecodeString(s.Signature); err != nil || len(sig) != ed25519.SignatureSize || hex.EncodeToString(sig) != s.Signature {
		return nil, bad("seal signature hex")
	}
	return canonical(s)
}

// VerifySeal checks canonical seal bytes against the manifest bytes and the
// signer pinned in the plan: the set digest, the signer fingerprint and the
// Ed25519 signature over the set digest.
func VerifySeal(sealBytes, manifest []byte, pinned ed25519.PublicKey) error {
	var s Seal
	if err := strictDecode(sealBytes, &s); err != nil {
		return err
	}
	again, err := EncodeSeal(s)
	if err != nil {
		return err
	}
	if !bytes.Equal(again, sealBytes) {
		return bad("noncanonical seal")
	}
	digest := sha256.Sum256(manifest)
	if s.SetSHA256 != hex.EncodeToString(digest[:]) {
		return bad("seal set digest differs from the manifest")
	}
	if len(pinned) != ed25519.PublicKeySize || s.Signer != SignerFingerprint(pinned) {
		return bad("seal signer is not the pinned signer")
	}
	sig, _ := hex.DecodeString(s.Signature)
	if !ed25519.Verify(pinned, digest[:], sig) {
		return bad("seal signature does not verify")
	}
	return nil
}

// EncodeInventoryRecord validates one record and returns canonical bytes.
func EncodeInventoryRecord(r InventoryRecord) ([]byte, error) {
	if r.Schema != InventorySchema || !slices.Contains(InventoryStates, r.State) {
		return nil, bad("inventory schema/state")
	}
	err := firstErr(checkU64(r.Sequence), checkUUID(r.Set), checkHash(r.Component), checkHash(r.StreamSHA256),
		checkU64(r.Length), checkBounded(1024)(r.Destination))
	if err != nil {
		return nil, err
	}
	if r.Sequence == "0" || (r.PreviousSHA256 == nil) != (r.Sequence == "1") {
		return nil, bad("inventory sequence/previous")
	}
	if r.PreviousSHA256 != nil {
		if err := checkHash(*r.PreviousSHA256); err != nil {
			return nil, err
		}
	}
	if t, err := time.Parse(time.RFC3339, r.Time); err != nil || t.UTC().Format(time.RFC3339) != r.Time {
		return nil, bad("inventory time is not canonical RFC 3339 UTC")
	}
	return canonical(r)
}

// InventoryHead is the verified state of an inventory chain: its last
// sequence and digest, and the latest state of every component.
type InventoryHead struct {
	Sequence uint64
	Digest   [32]byte
	States   map[string]string
}

// VerifyInventory checks a whole chain from sequence 1: canonical records,
// consecutive sequences, previous_sha256 links and one set.
func VerifyInventory(chain [][]byte) (InventoryHead, error) {
	head := InventoryHead{States: map[string]string{}}
	var set string
	for i, raw := range chain {
		var r InventoryRecord
		if len(raw) > maxInventory {
			return InventoryHead{}, bad("inventory record too large")
		}
		if err := strictDecode(raw, &r); err != nil {
			return InventoryHead{}, err
		}
		again, err := EncodeInventoryRecord(r)
		if err != nil {
			return InventoryHead{}, err
		}
		if !bytes.Equal(again, raw) || r.Sequence != u64s(uint64(i+1)) {
			return InventoryHead{}, bad("inventory record %d noncanonical or out of sequence", i+1)
		}
		if i > 0 && (*r.PreviousSHA256 != hex.EncodeToString(head.Digest[:]) || r.Set != set) {
			return InventoryHead{}, bad("inventory link or set broken at %d", i+1)
		}
		set = r.Set
		head.Sequence, head.Digest = uint64(i+1), sha256.Sum256(raw)
		head.States[r.Component] = r.State
	}
	return head, nil
}

// AllReceivedVerified fails unless every component's latest state is
// RECEIVED_VERIFIED.
func (h InventoryHead) AllReceivedVerified(components []string) error {
	for _, c := range components {
		if h.States[c] != "RECEIVED_VERIFIED" {
			return bad("component %s is not RECEIVED_VERIFIED", c)
		}
	}
	return nil
}

func canonical(v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var generic any
	if err := dec.Decode(&generic); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(generic); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

func strictDecode(b []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return err
	}
	if d.More() {
		return errors.New("snapshot: trailing document data")
	}
	return nil
}

func checkUUID(s string) error {
	if len(s) != 36 {
		return bad("uuid %q", s)
	}
	for i, c := range s {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return bad("uuid %q", s)
			}
		} else if !isLowerHex(c) {
			return bad("uuid %q", s)
		}
	}
	if s == "00000000-0000-0000-0000-000000000000" {
		return bad("zero uuid")
	}
	return nil
}

func checkHash(s string) error {
	if len(s) != 64 || strings.IndexFunc(s, func(c rune) bool { return !isLowerHex(c) }) >= 0 {
		return bad("hash %q", s)
	}
	return nil
}

func isLowerHex(c rune) bool { return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' }

func checkU64(s string) error {
	var n uint64
	if s == "" || len(s) > 20 || (len(s) > 1 && s[0] == '0') {
		return bad("u64 %q", s)
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return bad("u64 %q", s)
		}
		d := uint64(c - '0')
		if n > (^uint64(0)-d)/10 {
			return bad("u64 %q overflows", s)
		}
		n = n*10 + d
	}
	return nil
}

func u64s(n uint64) string {
	b, _ := json.Marshal(n)
	return string(b)
}
