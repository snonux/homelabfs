package restore

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/snapshot"
)

// The unit fixture is the S01 shared setup without history: three nodes,
// one volume, nine allowlist entries, a CUT and a RELEASED record, one
// hold-ack per entry, a sealed manifest and a verified inventory. The full
// path (closure checkpoint, restored streams) runs in simtest
// trace_s01_test.go.

func id(b byte) record.UUID {
	var u record.UUID
	for i := range u {
		u[i] = b
	}
	return u
}

func hash(b byte) record.Hash {
	var h record.Hash
	for i := range h {
		h[i] = b
	}
	return h
}

var nodes = []byte{0x0a, 0x0b, 0x0c}

func launch(n byte) record.Launch { return record.Launch{Node: id(n), Incarnation: id(n + 0x40)} }

func stream(origin byte) record.OriginStream {
	return record.OriginStream{Cluster: id(0xc1), Volume: id(0xf1), Generation: id(0x22), Configuration: id(0x33), Epoch: 1, Origin: id(origin), Journal: id(origin + 0x80)}
}

func logRef(seq uint64, kind uint16) record.NormalRef {
	return record.NormalRef{Stream: stream(0x0a), Sequence: seq, Creator: launch(0x0a), Kind: kind, SHA256: hash(byte(seq))}
}

type fixture struct {
	in   Input
	key  ed25519.PrivateKey
	man  snapshot.RecoverySet
	root string
}

func allowlist() admin.SnapshotAllowlist {
	vol := id(0xf1).String()
	var es []admin.SnapshotAllowlistEntry
	for i, n := range nodes {
		host, node := fmt.Sprintf("hfs-test%d", i), id(n).String()
		es = append(es,
			admin.SnapshotAllowlistEntry{Node: node, Host: host, Dataset: fmt.Sprintf("hfsctl%d/control/hfs-run-7/node", i), DatasetGUID: strconv.Itoa(100 + 3*i), Role: "control", Children: []string{}, EncryptionRoot: "root", KeyID: "k"},
			admin.SnapshotAllowlistEntry{Node: node, Host: host, Dataset: fmt.Sprintf("hfsdata%d/data/hfs-run-7/v1", i), DatasetGUID: strconv.Itoa(101 + 3*i), Role: "data", Volume: &vol, Children: []string{}, EncryptionRoot: "root", KeyID: "k"},
			admin.SnapshotAllowlistEntry{Node: node, Host: host, Dataset: fmt.Sprintf("hfsjrnl%d/journal/hfs-run-7/v1", i), DatasetGUID: strconv.Itoa(102 + 3*i), Role: "journal", Volume: &vol, Children: []string{}, EncryptionRoot: "root", KeyID: "k"})
	}
	slices.SortFunc(es, func(a, b admin.SnapshotAllowlistEntry) int {
		return strings.Compare(a.Node+"\x00"+a.Dataset, b.Node+"\x00"+b.Dataset)
	})
	return admin.SnapshotAllowlist{Schema: admin.SnapshotAllowlistSchema, Run: id(0x77).String(), RunK: "7", PlanSHA256: strings.Repeat("03", 32),
		Cluster: id(0xc1).String(), Closure: id(0xc2).String(), HoldPrefix: "hfs_canary_7_", Entries: es}
}

func storageOf(e admin.SnapshotAllowlistEntry, set record.UUID, snapGUID int) snapshot.StorageEntry {
	tag := "hfs_canary_7_" + set.String()
	return snapshot.StorageEntry{Node: e.Node, Host: e.Host, Role: e.Role, Volume: e.Volume, Dataset: e.Dataset, DatasetGUID: e.DatasetGUID,
		Snapshot: e.Dataset + "@" + tag, SnapshotGUID: strconv.Itoa(snapGUID), CreateTXG: "6", HoldTag: tag, Children: []snapshot.StorageChild{},
		EncryptionRoot: e.EncryptionRoot, KeyID: e.KeyID, ReferencedBytes: "4096", WrittenBytes: "1024"}
}

func cut() record.NormalCut {
	return record.NormalCut{Volume: id(0xf1), Selected: record.SelectedRef{Slot: record.OrderedSlot{Authority: hash(0xa1), Sequencer: launch(0x0a), Serial: 2},
		Certificate: record.NormalRef{Stream: stream(0x0a), Sequence: 6, Creator: launch(0x0a), Kind: record.NormalSelectionKind, SHA256: hash(0x66)}}}
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	set := id(0x5e)
	allow := allowlist()
	allowBytes, err := admin.EncodeSnapshotAllowlist(allow)
	if err != nil {
		t.Fatal(err)
	}
	ad := sha256.Sum256(allowBytes)
	f := &fixture{key: ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize)), root: t.TempDir()}
	cutRef, relRef := logRef(2, snapshot.BarrierKind), logRef(12, snapshot.BarrierKind)
	base := snapshot.Barrier{Closure: id(0xc2), Set: set, Request: hash(0x01), Allowlist: ad, Plan: hash(0x03), Authority: hash(0xa1), GateMS: 1, CutMS: 1, HoldMS: 1}
	f.in.Cut, f.in.CutRef = base, cutRef
	f.in.Cut.Phase, f.in.Cut.Previous = snapshot.PhaseCut, ptr(logRef(1, snapshot.BarrierKind))
	f.in.Cut.Checkpoint, f.in.Cut.Cuts = ptr(hash(0x0c)), []record.NormalCut{cut()}
	f.in.Cut.Floors = []snapshot.Floor{{Stream: stream(0x0a), Floor: 1}}
	f.in.Released, f.in.ReleasedRef = base, relRef
	f.in.Released.Phase, f.in.Released.Previous = snapshot.PhaseReleased, ptr(cutRef)
	coord := []byte("test-etcd export")
	cd := sha256.Sum256(coord)
	cuts, err := snapshot.ManifestCuts(f.in.Cut.Cuts)
	if err != nil {
		t.Fatal(err)
	}
	barrier, err := snapshot.ManifestBarrier(relRef)
	if err != nil {
		t.Fatal(err)
	}
	f.man = snapshot.RecoverySet{Schema: snapshot.RecoverySetSchema, Set: set.String(), Barrier: barrier, CheckpointSHA256: strings.Repeat("0c", 32),
		Cuts: cuts, AllowlistSHA256: hex.EncodeToString(ad[:]), PlanSHA256: strings.Repeat("03", 32),
		Coordination: snapshot.Coordination{Revision: "42", Format: "memory-coord/1", SHA256: hex.EncodeToString(cd[:]), Length: strconv.Itoa(len(coord))},
		Sections:     map[string]json.RawMessage{}}
	for _, s := range snapshot.ManifestSections {
		f.man.Sections[s] = json.RawMessage(`{}`)
	}
	f.addEntries(t, allow, set, cutRef)
	f.in.Run, f.in.Cluster, f.in.Closure, f.in.Allowlist, f.in.Coordination = id(0x77), id(0xc1), id(0xc2), allowBytes, coord
	for _, n := range nodes {
		f.in.Nodes = append(f.in.Nodes, Node{ID: id(n), Live: []string{filepath.Join(f.root, "live", id(n).String())}})
	}
	f.seal(t)
	return f
}

// addEntries adds one storage entry, one hold-ack and one restored
// component per allowlist entry.
func (f *fixture) addEntries(t *testing.T, allow admin.SnapshotAllowlist, set record.UUID, cutRef record.NormalRef) {
	t.Helper()
	for i, e := range allow.Entries {
		se := storageOf(e, set, 500+i)
		f.man.Storage = append(f.man.Storage, se)
		d, err := snapshot.StorageEntryDigest(se)
		if err != nil {
			t.Fatal(err)
		}
		node, _ := fsapi.ParseUUID(e.Node)
		g, _ := strconv.ParseUint(e.DatasetGUID, 10, 64)
		ackRef := logRef(uint64(3+i), snapshot.HoldAckKind)
		f.in.Released.Acks = append(f.in.Released.Acks, ackRef)
		f.in.Acks = append(f.in.Acks, snapshot.HoldAck{Closure: id(0xc2), Set: set, Node: node, Barrier: cutRef, Dataset: e.Dataset, DatasetGUID: g,
			Snapshot: se.Snapshot, SnapshotGUID: uint64(500 + i), CreateTXG: 6, HoldTag: se.HoldTag, Holder: "tool", Children: []snapshot.Child{}, Entry: d})
		f.in.Components = append(f.in.Components, Component{Node: node, Dataset: e.Dataset, Target: f.target(e), DatasetGUID: g, SnapshotGUID: uint64(500 + i)})
	}
}

func (f *fixture) target(e admin.SnapshotAllowlistEntry) string {
	return filepath.Join(f.root, "restore", e.Node, filepath.Base(e.Dataset)+"-"+e.Role)
}

// seal re-encodes the manifest, seals it and rebuilds the inventory with
// every component RECEIVED_VERIFIED.
func (f *fixture) seal(t *testing.T) {
	t.Helper()
	b, err := snapshot.EncodeRecoverySet(f.man)
	if err != nil {
		t.Fatal(err)
	}
	f.in.Manifest = b
	d := sha256.Sum256(b)
	s, err := snapshot.EncodeSeal(snapshot.Seal{Schema: snapshot.SealSchema, SetSHA256: hex.EncodeToString(d[:]),
		Signer: snapshot.SignerFingerprint(f.key.Public().(ed25519.PublicKey)), Algorithm: "ed25519", Signature: hex.EncodeToString(ed25519.Sign(f.key, d[:]))})
	if err != nil {
		t.Fatal(err)
	}
	f.in.Seal, f.in.Signer = s, f.key.Public().(ed25519.PublicKey)
	var comps []string
	for _, e := range f.man.Storage {
		d, err := snapshot.StorageEntryDigest(e)
		if err != nil {
			t.Fatal(err)
		}
		comps = append(comps, hex.EncodeToString(d[:]))
	}
	comps = append(comps, f.man.Coordination.SHA256)
	f.in.Inventory = nil
	var prev *string
	for i, c := range comps {
		r, err := snapshot.EncodeInventoryRecord(snapshot.InventoryRecord{Schema: snapshot.InventorySchema, Sequence: strconv.Itoa(i + 1), PreviousSHA256: prev,
			Set: f.man.Set, Component: c, State: "RECEIVED_VERIFIED", Destination: "offhost", StreamSHA256: c, Length: "1", Time: "2026-12-13T00:00:00Z"})
		if err != nil {
			t.Fatal(err)
		}
		h := sha256.Sum256(r)
		p := hex.EncodeToString(h[:])
		prev = &p
		f.in.Inventory = append(f.in.Inventory, r)
	}
}

func ptr[T any](v T) *T { return &v }

func requireReason(t *testing.T, err error, reason Reason) {
	t.Helper()
	r, ok := AsRefusal(err)
	if !ok || r.Reason != reason {
		t.Fatalf("want refusal %s, got %v", reason, err)
	}
}
