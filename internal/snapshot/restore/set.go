package restore

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strconv"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/snapshot"
)

// key names one allowlist entry and its storage component.
type key struct {
	node    record.UUID
	dataset string
}

// setFacts are the verified facts of the sealed set.
type setFacts struct {
	manifest snapshot.RecoverySet
	digest   record.Hash
	entries  map[key]snapshot.StorageEntry
	nodes    []record.UUID // allowlist nodes, sorted
}

// verifySet checks the seal, the manifest, the allowlist, the kind 24/25
// records and the inventory. It reads nothing but its input.
func verifySet(in Input) (setFacts, error) {
	if err := snapshot.VerifySeal(in.Seal, in.Manifest, in.Signer); err != nil {
		return setFacts{}, refuse(ReasonSeal, "%v", err)
	}
	m, err := snapshot.DecodeRecoverySet(in.Manifest)
	if err != nil {
		return setFacts{}, refuse(ReasonManifest, "%v", err)
	}
	allow, err := verifyAllowlist(in, m)
	if err != nil {
		return setFacts{}, err
	}
	if err := verifyRecords(in, m); err != nil {
		return setFacts{}, err
	}
	facts := setFacts{manifest: m, digest: sha256.Sum256(in.Manifest), entries: map[key]snapshot.StorageEntry{}}
	if err := verifyStorage(in, m, allow, &facts); err != nil {
		return setFacts{}, err
	}
	if err := verifyInventory(in, m); err != nil {
		return setFacts{}, err
	}
	return facts, nil
}

func verifyAllowlist(in Input, m snapshot.RecoverySet) (admin.SnapshotAllowlist, error) {
	allow, err := admin.DecodeSnapshotAllowlist(in.Allowlist)
	if err != nil {
		return allow, refuse(ReasonManifest, "allowlist: %v", err)
	}
	d := sha256.Sum256(in.Allowlist)
	if hex.EncodeToString(d[:]) != m.AllowlistSHA256 || allow.PlanSHA256 != m.PlanSHA256 {
		return allow, refuse(ReasonBinding, "allowlist or plan digest differs from the manifest")
	}
	if allow.Run != in.Run.String() || allow.Cluster != in.Cluster.String() || allow.Closure != in.Closure.String() {
		return allow, refuse(ReasonForeign, "allowlist of run %s, cluster %s, closure %s", allow.Run, allow.Cluster, allow.Closure)
	}
	return allow, nil
}

// verifyRecords binds the manifest to the set's CUT and RELEASED records.
func verifyRecords(in Input, m snapshot.RecoverySet) error {
	c, r := in.Cut, in.Released
	switch {
	case c.Phase != snapshot.PhaseCut || r.Phase != snapshot.PhaseReleased:
		return refuse(ReasonBinding, "set records are %s and %s, want CUT and RELEASED", c.Phase, r.Phase)
	case c.Closure != in.Closure || r.Closure != in.Closure || c.Set != r.Set || m.Set != c.Set.String():
		return refuse(ReasonBinding, "set records name another closure or set")
	case c.Request != r.Request || c.Allowlist != r.Allowlist || c.Plan != r.Plan || c.Authority != r.Authority:
		return refuse(ReasonBinding, "CUT and RELEASED repeat different request values")
	case c.Checkpoint == nil || hex.EncodeToString(c.Checkpoint[:]) != m.CheckpointSHA256:
		return refuse(ReasonBinding, "manifest checkpoint differs from the CUT record")
	case hex.EncodeToString(c.Allowlist[:]) != m.AllowlistSHA256 || hex.EncodeToString(c.Plan[:]) != m.PlanSHA256:
		return refuse(ReasonBinding, "manifest allowlist or plan differs from the CUT record")
	}
	cuts, err := snapshot.ManifestCuts(c.Cuts)
	if err != nil || !slices.Equal(cuts, m.Cuts) {
		return refuse(ReasonBinding, "manifest cuts differ from the CUT record")
	}
	barrier, err := snapshot.ManifestBarrier(in.ReleasedRef)
	if err != nil || barrier != m.Barrier || in.CutRef.Kind != snapshot.BarrierKind {
		return refuse(ReasonBinding, "manifest barrier is not the RELEASED record")
	}
	return nil
}

// verifyStorage requires one storage entry per allowlist entry, equal in
// every allowlist field, and one hold-ack per entry naming the CUT record
// and the entry's canonical hash.
func verifyStorage(in Input, m snapshot.RecoverySet, allow admin.SnapshotAllowlist, f *setFacts) error {
	byKey := map[key]snapshot.StorageEntry{}
	for _, e := range m.Storage {
		k, err := keyOf(e.Node, e.Dataset)
		if err != nil {
			return refuse(ReasonStorage, "%v", err)
		}
		byKey[k] = e
	}
	if len(byKey) != len(allow.Entries) {
		return refuse(ReasonMissing, "%d storage entries for %d allowlist entries", len(byKey), len(allow.Entries))
	}
	tag := allow.HoldPrefix + m.Set
	for _, a := range allow.Entries {
		k, err := keyOf(a.Node, a.Dataset)
		if err != nil {
			return refuse(ReasonStorage, "%v", err)
		}
		e, ok := byKey[k]
		if !ok {
			return refuse(ReasonMissing, "no storage entry for %s %s", a.Node, a.Dataset)
		}
		if e.Role != a.Role || e.DatasetGUID != a.DatasetGUID || !sameVolume(e.Volume, a.Volume) || e.HoldTag != tag || e.Snapshot != a.Dataset+"@"+tag ||
			e.EncryptionRoot != a.EncryptionRoot || e.KeyID != a.KeyID {
			return refuse(ReasonStorage, "storage entry %s differs from its allowlist entry", a.Dataset)
		}
		f.entries[k] = e
		if !slices.Contains(f.nodes, k.node) {
			f.nodes = append(f.nodes, k.node)
		}
	}
	slices.SortFunc(f.nodes, func(a, b record.UUID) int { return bytes.Compare(a[:], b[:]) })
	return verifyAcks(in, f.entries)
}

func verifyAcks(in Input, entries map[key]snapshot.StorageEntry) error {
	if len(in.Acks) != len(entries) || len(in.Released.Acks) != len(entries) {
		return refuse(ReasonStorage, "%d hold-acks (%d in RELEASED) for %d components", len(in.Acks), len(in.Released.Acks), len(entries))
	}
	seen := map[key]bool{}
	for _, a := range in.Acks {
		k := key{a.Node, a.Dataset}
		e, ok := entries[k]
		if !ok || seen[k] || a.Set != in.Cut.Set || a.Closure != in.Closure || a.Barrier != in.CutRef {
			return refuse(ReasonStorage, "hold-ack for %s is unknown, repeated or of another barrier", a.Dataset)
		}
		seen[k] = true
		d, err := snapshot.StorageEntryDigest(e)
		if err != nil || record.Hash(d) != a.Entry || strconv.FormatUint(a.SnapshotGUID, 10) != e.SnapshotGUID ||
			strconv.FormatUint(a.DatasetGUID, 10) != e.DatasetGUID || a.Snapshot != e.Snapshot {
			return refuse(ReasonStorage, "hold-ack for %s differs from its storage entry", a.Dataset)
		}
	}
	return nil
}

// verifyInventory requires a verified chain of this set in which every
// storage component and the coordination export are RECEIVED_VERIFIED.
func verifyInventory(in Input, m snapshot.RecoverySet) error {
	head, err := snapshot.VerifyInventory(in.Inventory)
	if err != nil || head.Sequence == 0 {
		return refuse(ReasonInventory, "inventory chain: %v", err)
	}
	var first snapshot.InventoryRecord
	if err := json.Unmarshal(in.Inventory[0], &first); err != nil || first.Set != m.Set {
		return refuse(ReasonInventory, "inventory of another set")
	}
	components := []string{m.Coordination.SHA256}
	for _, e := range m.Storage {
		d, err := snapshot.StorageEntryDigest(e)
		if err != nil {
			return refuse(ReasonStorage, "%v", err)
		}
		components = append(components, hex.EncodeToString(d[:]))
	}
	if err := head.AllReceivedVerified(components); err != nil {
		return refuse(ReasonInventory, "%v", err)
	}
	return nil
}

func keyOf(node, dataset string) (key, error) {
	id, err := fsapi.ParseUUID(node)
	return key{id, dataset}, err
}

func sameVolume(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}
