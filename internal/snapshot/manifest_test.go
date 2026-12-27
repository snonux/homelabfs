package snapshot

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
)

func storageEntry() StorageEntry {
	vol := "f1f1f1f1-f1f1-f1f1-f1f1-f1f1f1f1f1f1"
	return StorageEntry{Node: "0a0a0a0a-0a0a-0a0a-0a0a-0a0a0a0a0a0a", Host: "hfs-test0", Role: "data", Volume: &vol,
		Dataset: "hfsdata0/data/hfs-run-7/vol1", DatasetGUID: "11", Snapshot: "hfsdata0/data/hfs-run-7/vol1@hfs_canary_7_s",
		SnapshotGUID: "12", CreateTXG: "13", HoldTag: "hfs_canary_7_s", Children: []StorageChild{},
		EncryptionRoot: "hfsdata0/data", KeyID: "test-key-1", ReferencedBytes: "4096", WrittenBytes: "1024"}
}

func sections() map[string]json.RawMessage {
	out := map[string]json.RawMessage{}
	for _, s := range ManifestSections {
		out[s] = json.RawMessage(`{}`)
	}
	return out
}

func manifest(t *testing.T) RecoverySet {
	t.Helper()
	b, err := encodeRef(ref(0x0a, 8, BarrierKind), []uint16{BarrierKind})
	if err != nil {
		t.Fatal(err)
	}
	c, err := encodeCut(cut())
	if err != nil {
		t.Fatal(err)
	}
	return RecoverySet{Schema: RecoverySetSchema, Set: "5e5e5e5e-5e5e-5e5e-5e5e-5e5e5e5e5e5e", Barrier: hex.EncodeToString(b),
		CheckpointSHA256: strings.Repeat("0c", 32), Cuts: []string{hex.EncodeToString(c)},
		AllowlistSHA256: strings.Repeat("02", 32), PlanSHA256: strings.Repeat("03", 32),
		Coordination: Coordination{Revision: "42", Format: "etcd-snapshot-v3", SHA256: strings.Repeat("e7", 32), Length: "8192"},
		Storage:      []StorageEntry{storageEntry()}, Sections: sections()}
}

func TestRecoverySetCanonicalRoundTrip(t *testing.T) {
	m := manifest(t)
	b, err := EncodeRecoverySet(m)
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "recovery_set", b)
	back, err := DecodeRecoverySet(b)
	if err != nil {
		t.Fatal(err)
	}
	again, err := EncodeRecoverySet(back)
	if err != nil || !bytes.Equal(again, b) {
		t.Fatalf("re-encode differs: %v", err)
	}
	// Whitespace is not canonical.
	if _, err := DecodeRecoverySet(append([]byte(" "), b...)); err == nil {
		t.Fatal("noncanonical bytes accepted")
	}
}

func TestRecoverySetRefusesInvalid(t *testing.T) {
	cases := map[string]func(*RecoverySet){
		"schema":          func(m *RecoverySet) { m.Schema = "homelabfs.recovery-set/2" },
		"uppercase set":   func(m *RecoverySet) { m.Set = strings.ToUpper(m.Set) },
		"bad hash":        func(m *RecoverySet) { m.PlanSHA256 = "zz" },
		"no storage":      func(m *RecoverySet) { m.Storage = nil },
		"missing section": func(m *RecoverySet) { delete(m.Sections, ManifestSections[0]) },
		"extra section":   func(m *RecoverySet) { m.Sections["extra"] = json.RawMessage(`{}`) },
		"null section":    func(m *RecoverySet) { m.Sections[ManifestSections[1]] = json.RawMessage(`null`) },
		"barrier not 24": func(m *RecoverySet) {
			b, _ := encodeRef(ref(0x0a, 8, HoldAckKind), nil)
			m.Barrier = hex.EncodeToString(b)
		},
		"no cuts":           func(m *RecoverySet) { m.Cuts = nil },
		"duplicate storage": func(m *RecoverySet) { m.Storage = append(m.Storage, m.Storage[0]) },
		"storage bad role":  func(m *RecoverySet) { m.Storage[0].Role = "other" },
		"control with volume": func(m *RecoverySet) {
			m.Storage[0].Role = "control"
		},
		"snapshot not dataset@tag": func(m *RecoverySet) { m.Storage[0].Snapshot = "x@y" },
		"u64 leading zero":         func(m *RecoverySet) { m.Storage[0].DatasetGUID = "011" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			m := manifest(t)
			mutate(&m)
			if _, err := EncodeRecoverySet(m); err == nil {
				t.Fatal("encode accepted an invalid manifest")
			}
		})
	}
}

func TestStorageEntryDigestIsItsCanonicalBytes(t *testing.T) {
	e := storageEntry()
	d, err := StorageEntryDigest(e)
	if err != nil {
		t.Fatal(err)
	}
	b, err := canonical(e)
	if err != nil {
		t.Fatal(err)
	}
	if d != sha256.Sum256(b) {
		t.Fatal("entry digest is not the SHA-256 of its canonical bytes")
	}
	e.WrittenBytes = "1025"
	d2, _ := StorageEntryDigest(e)
	if d2 == d {
		t.Fatal("a changed entry kept its digest")
	}
}

func TestSealVerifies(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(bytes.NewReader(bytes.Repeat([]byte{7}, 64)))
	if err != nil {
		t.Fatal(err)
	}
	b, err := EncodeRecoverySet(manifest(t))
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(b)
	seal := Seal{Schema: SealSchema, SetSHA256: hex.EncodeToString(digest[:]), Signer: SignerFingerprint(pub),
		Algorithm: "ed25519", Signature: hex.EncodeToString(ed25519.Sign(priv, digest[:]))}
	sb, err := EncodeSeal(seal)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifySeal(sb, b, pub); err != nil {
		t.Fatal(err)
	}
	other, _, _ := ed25519.GenerateKey(bytes.NewReader(bytes.Repeat([]byte{8}, 64)))
	if err := VerifySeal(sb, b, other); err == nil {
		t.Fatal("seal verified against an unpinned signer")
	}
	if err := VerifySeal(sb, append(bytes.Clone(b[:len(b)-1]), ' '), pub); err == nil {
		t.Fatal("seal verified a different manifest")
	}
	seal.Signature = hex.EncodeToString(make([]byte, 64))
	sb, _ = EncodeSeal(seal)
	if err := VerifySeal(sb, b, pub); err == nil {
		t.Fatal("a bad signature verified")
	}
}

func inventory(t *testing.T, states ...string) [][]byte {
	t.Helper()
	var out [][]byte
	var prev *string
	for i, s := range states {
		r := InventoryRecord{Schema: InventorySchema, Sequence: u64s(uint64(i + 1)), PreviousSHA256: prev,
			Set: "5e5e5e5e-5e5e-5e5e-5e5e-5e5e5e5e5e5e", Component: strings.Repeat("ee", 32), State: s,
			Destination: "f2:zdata/backup", StreamSHA256: strings.Repeat("ab", 32), Length: "100", Time: "2026-12-13T10:00:00Z"}
		b, err := EncodeInventoryRecord(r)
		if err != nil {
			t.Fatal(err)
		}
		d := sha256.Sum256(b)
		h := hex.EncodeToString(d[:])
		prev = &h
		out = append(out, b)
	}
	return out
}

func TestInventoryChain(t *testing.T) {
	chain := inventory(t, "CAPTURED", "TRANSFERRING", "RECEIVED_VERIFIED")
	head, err := VerifyInventory(chain)
	if err != nil {
		t.Fatal(err)
	}
	comp := strings.Repeat("ee", 32)
	if head.Sequence != 3 || head.States[comp] != "RECEIVED_VERIFIED" {
		t.Fatalf("head %+v", head)
	}
	if err := head.AllReceivedVerified([]string{comp}); err != nil {
		t.Fatal(err)
	}
	if err := head.AllReceivedVerified([]string{comp, strings.Repeat("ef", 32)}); err == nil {
		t.Fatal("a component without a record counted as received")
	}
	// A broken link, a skipped sequence and a FAILED tail all fail closed.
	if _, err := VerifyInventory([][]byte{chain[0], chain[2]}); err == nil {
		t.Fatal("a broken chain verified")
	}
	if _, err := VerifyInventory(chain[1:]); err == nil {
		t.Fatal("a chain not starting at 1 verified")
	}
	failed := inventory(t, "CAPTURED", "FAILED")
	h2, err := VerifyInventory(failed)
	if err != nil {
		t.Fatal(err)
	}
	if err := h2.AllReceivedVerified([]string{comp}); err == nil {
		t.Fatal("a FAILED component counted as received")
	}
	if _, err := EncodeInventoryRecord(InventoryRecord{Schema: InventorySchema, Sequence: "1", State: "DONE"}); err == nil {
		t.Fatal("an unknown state encoded")
	}
}

// A saved entry is read back only in its exact bytes: its digest is in an ack.
func TestStorageEntryBytes(t *testing.T) {
	e := StorageEntry{Node: "11111111-1111-4111-8111-111111111111", Host: "h", Role: "control", Dataset: "p/control/hfs-run-7/x", DatasetGUID: "1", Snapshot: "p/control/hfs-run-7/x@t",
		SnapshotGUID: "2", CreateTXG: "3", HoldTag: "t", Children: []StorageChild{}, EncryptionRoot: "-", KeyID: "k", ReferencedBytes: "4", WrittenBytes: "5"}
	raw, err := EncodeStorageEntry(e)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := DecodeStorageEntry(raw); err != nil || got.WrittenBytes != "5" || got.Volume != nil {
		t.Fatalf("%+v %v", got, err)
	}
	for _, bad := range []string{"", "{}", string(raw) + "\n", string(raw) + "{}", strings.Replace(string(raw), `"5"`, `"05"`, 1), strings.Replace(string(raw), `{`, `{"more":1,`, 1)} {
		if _, err := DecodeStorageEntry([]byte(bad)); err == nil {
			t.Errorf("%q was read", bad)
		}
	}
}
