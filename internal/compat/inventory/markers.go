package inventory

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strings"

	"git.buetow.org/homelabfs/internal/compat"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/emergency"
)

// versionHead is the version part every JSON v1 store marker begins with.
type versionHead struct {
	Magic string `json:"magic"`
	Major uint16 `json:"major"`
	Minor uint16 `json:"minor"`
}

// jsonHead reads the version head without rejecting the other fields, so an
// unsupported version can still be named.
func jsonHead(raw []byte) (versionHead, error) {
	var h versionHead
	err := json.Unmarshal(raw, &h)
	return h, err
}

// strict decodes exactly one JSON value with no unknown field and nothing but
// whitespace after it.
func strict(raw []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return err
	}
	if d.More() {
		return fmt.Errorf("trailing JSON value")
	}
	return nil
}

func corrupt(f *Finding, detail string) {
	f.Outcome, f.Detail = compat.OutcomeCorrupt, detail
}

func unsupported(f *Finding, detail string) {
	f.Outcome, f.Detail = compat.OutcomeUnsupportedVersion, detail
}

// storeFamily maps a store-marker version (format.json, catalog.json) to its
// family and the capability needed to read it: 1.0 is v1, 2.0 is E2
// (Emergency-format l.866-873), and for the store marker only 3.0 is the v1
// core with block checksums (g55, Storage-core design 4.1). ok is false for
// every other version.
func storeFamily(magic string, major, minor uint16) (compat.Family, Capabilities, bool) {
	switch {
	case major == 1 && minor == 0:
		return compat.FamilyLegacy, V1, true
	case major == 2 && minor == 0:
		return compat.FamilyEmergency, E2, true
	case magic == "HOMELABFS-STORE" && major == 3 && minor == 0:
		return compat.FamilyLegacy, Store3, true
	}
	return 0, 0, false
}

// versioned checks magic and version of a JSON store marker and fills f.
// It returns false when f is already a refusal.
func versioned(f *Finding, raw []byte, magic string, r Reader) bool {
	h, err := jsonHead(raw)
	if err != nil {
		corrupt(f, "malformed JSON: "+err.Error())
		return false
	}
	if h.Magic != magic {
		corrupt(f, fmt.Sprintf("magic %q, want %q", h.Magic, magic))
		return false
	}
	f.Major, f.Minor = h.Major, h.Minor
	fam, need, ok := storeFamily(magic, h.Major, h.Minor)
	if !ok {
		unsupported(f, fmt.Sprintf("%s %d.%d is not a defined version", magic, h.Major, h.Minor))
		return false
	}
	f.Family = fam
	if !r.Caps.Has(need) {
		unsupported(f, fmt.Sprintf("%s %d.%d needs a reader this binary lacks", magic, h.Major, h.Minor))
		return false
	}
	return true
}

type idWire struct {
	Home       string `json:"home_uuid"`
	Allocation string `json:"allocation_uuid"`
}

type storeMarker struct {
	versionHead
	Role   string `json:"role"`
	Volume string `json:"volume_uuid"`
	Root   idWire `json:"root_object_id"`
}

// classifyStoreMarker classifies data/ or journal/ format.json (S14). The
// role must equal the directory; the root's home must equal the volume.
func classifyStoreMarker(f *Finding, raw []byte, parent string, r Reader) {
	if !versioned(f, raw, "HOMELABFS-STORE", r) {
		return
	}
	var m storeMarker
	if err := strict(raw, &m); err != nil {
		corrupt(f, "store marker schema: "+err.Error())
		return
	}
	vol, e1 := fsapi.ParseUUID(m.Volume)
	home, e2 := fsapi.ParseUUID(m.Root.Home)
	alloc, e3 := fsapi.ParseUUID(m.Root.Allocation)
	switch {
	case m.Role != parent:
		corrupt(f, fmt.Sprintf("role %q in %s/", m.Role, parent))
	case e1 != nil || e2 != nil || e3 != nil || !vol.Valid() || !alloc.Valid() || home != vol:
		corrupt(f, "store identity")
	case r.Volume.Valid() && vol != r.Volume:
		f.Outcome, f.Detail = compat.OutcomeForeign, "volume "+vol.String()+", configured "+r.Volume.String()
	default:
		f.Outcome, f.Detail = compat.OutcomeSupported, "volume "+vol.String()+" root "+alloc.String()
	}
}

// classifyCatalog classifies a storage checkpoint catalog.json (S16) by its
// version head only; storage.DecodeImage owns the full schema.
func classifyCatalog(f *Finding, raw []byte, _ string, r Reader) {
	if versioned(f, raw, "HOMELABFS-CATALOG", r) {
		f.Outcome, f.Detail = compat.OutcomeSupported, "version head accepted"
	}
}

// classifyStorageManifest classifies a storage checkpoint manifest.json
// (S17): version 1.0 only (no E2 form: E2 uses manifest.hfs, Emergency-format
// l.874) and the configured volume.
func classifyStorageManifest(f *Finding, raw []byte, _ string, r Reader) {
	h, err := jsonHead(raw)
	if err != nil {
		corrupt(f, "malformed JSON: "+err.Error())
		return
	}
	if h.Magic != "HOMELABFS-MANIFEST" {
		corrupt(f, fmt.Sprintf("magic %q", h.Magic))
		return
	}
	f.Major, f.Minor = h.Major, h.Minor
	if h.Major != 1 || h.Minor != 0 {
		unsupported(f, fmt.Sprintf("HOMELABFS-MANIFEST %d.%d is not defined", h.Major, h.Minor))
		return
	}
	f.Family = compat.FamilyLegacy
	if !r.Caps.Has(V1) {
		unsupported(f, "HOMELABFS-MANIFEST 1.0 needs a v1 reader")
		return
	}
	var id struct {
		Volume string `json:"volume_uuid"`
	}
	if err := json.Unmarshal(raw, &id); err != nil {
		corrupt(f, "manifest identity: "+err.Error())
		return
	}
	foreignOrSupported(f, id.Volume, r.Volume, "volume")
}

func foreignOrSupported(f *Finding, found string, want fsapi.UUID, what string) {
	u, err := fsapi.ParseUUID(found)
	switch {
	case err != nil || !u.Valid():
		corrupt(f, what+" identity")
	case want.Valid() && u != want:
		f.Outcome, f.Detail = compat.OutcomeForeign, what+" "+u.String()+", configured "+want.String()
	default:
		f.Outcome, f.Detail = compat.OutcomeSupported, what+" "+u.String()
	}
}

// classifyCurrent tells the three CURRENT forms apart by their first bytes:
// HFS2PTR (S20, E2), the storage pointer HOMELABFS-CURRENT (S18) and the
// checkpoint-root pointer with a Version field (S19).
func classifyCurrent(f *Finding, raw []byte, _ string, r Reader) {
	if bytes.HasPrefix(raw, []byte(emergency.PointerMagic)) {
		f.Surface, f.Family, f.Major = SurfaceE2Checkpoint, compat.FamilyEmergency, 2
		if !r.Caps.Has(E2) {
			unsupported(f, "HFS2PTR pointer needs an E2 reader")
			return
		}
		// The host control pointer (target kind 4, Emergency-format l.881)
		// lives in the control tree; every other CURRENT names kind 19.
		want := emergency.KindPublication
		if slices.Contains(strings.Split(f.Path, "/"), "control") {
			want = emergency.KindControl
		}
		if _, err := emergency.DecodePointer(raw, want); err != nil {
			corrupt(f, err.Error())
			return
		}
		f.Outcome, f.Detail = compat.OutcomeSupported, fmt.Sprintf("HFS2PTR to kind %d", want)
		return
	}
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err != nil {
		corrupt(f, "unknown CURRENT form")
		return
	}
	if _, ok := probe["Version"]; ok {
		f.Surface = SurfaceCheckpointRoot
		classifyRootVersion(f, raw, r)
		return
	}
	h, _ := jsonHead(raw)
	if h.Magic != "HOMELABFS-CURRENT" {
		corrupt(f, fmt.Sprintf("magic %q", h.Magic))
		return
	}
	f.Major = h.Major
	if h.Major != 1 || !r.Caps.Has(V1) {
		unsupported(f, fmt.Sprintf("HOMELABFS-CURRENT major %d", h.Major))
		return
	}
	f.Family, f.Outcome, f.Detail = compat.FamilyLegacy, compat.OutcomeSupported, "storage pointer"
}

// classifyRootManifest classifies checkpoint-root manifest-<uuid>.json (S19).
func classifyRootManifest(f *Finding, raw []byte, _ string, r Reader) {
	classifyRootVersion(f, raw, r)
}

// classifyRootVersion checks the Version field of the checkpoint-root JSON
// (its removed writer encoded Go field names); only version 1 exists.
func classifyRootVersion(f *Finding, raw []byte, r Reader) {
	var v struct {
		Version *uint16
	}
	if err := json.Unmarshal(raw, &v); err != nil || v.Version == nil {
		corrupt(f, "checkpoint-root JSON without Version")
		return
	}
	f.Major = *v.Version
	if *v.Version != 1 || !r.Caps.Has(V1) {
		unsupported(f, fmt.Sprintf("checkpoint-root version %d", *v.Version))
		return
	}
	f.Family, f.Outcome, f.Detail = compat.FamilyLegacy, compat.OutcomeSupported, "checkpoint-root version 1"
}

// classifyE2Manifest classifies manifest.hfs (S20): an HFS2OBJ kind 10.
func classifyE2Manifest(f *Finding, raw []byte, _ string, r Reader) {
	res := ClassifyObject(r.Caps, raw)
	f.Family, f.Major, f.Minor, f.Outcome, f.Detail = res.Family, res.Major, res.Minor, res.Outcome, res.Detail
	if res.Outcome == compat.OutcomeSupported && res.Kind != uint16(emergency.KindCheckpoint) {
		corrupt(f, fmt.Sprintf("manifest.hfs holds object kind %d, want 10", res.Kind))
	}
}

type clusterBinding struct {
	FormatVersion uint64 `json:"format_version"`
	Cluster       string `json:"cluster_id"`
	Node          string `json:"node_id"`
}

// classifyClusterBinding classifies control cluster.json (S27).
func classifyClusterBinding(f *Finding, raw []byte, _ string, r Reader) {
	var b clusterBinding
	if !bindingVersion(f, raw, &b, &b.FormatVersion, 2, r) { // 2: phase slots may be there (cluster.Lifetime.MarkPhaseSlots)
		return
	}
	bindingIdentity(f, b.Cluster, b.Node, r)
}

// classifyIncarnation classifies control incarnations/<uuid>.json (S27).
func classifyIncarnation(f *Finding, raw []byte, _ string, r Reader) {
	var b struct {
		clusterBinding
		Incarnation string `json:"incarnation_id"`
	}
	if name, _ := strings.CutSuffix(path.Base(f.Path), ".json"); r.TakesCutEnd && r.Caps.Has(V1) && !json.Valid(raw) && bytes.HasPrefix([]byte(`{"format_version":1,`), raw[:min(len(raw), 20)]) {
		if u, err := fsapi.ParseUUID(name); err == nil && u.Valid() { // the name is all that later starts take from it
			f.Family, f.Outcome, f.Detail = compat.FamilyLegacy, compat.OutcomeSupported, "a start that ended within its record"
			return
		}
	}
	if !bindingVersion(f, raw, &b, &b.FormatVersion, 1, r) {
		return
	}
	if u, err := fsapi.ParseUUID(b.Incarnation); err != nil || !u.Valid() {
		corrupt(f, "incarnation identity")
		return
	}
	bindingIdentity(f, b.Cluster, b.Node, r)
}

func bindingVersion(f *Finding, raw []byte, v any, version *uint64, newest uint64, r Reader) bool {
	var probe struct {
		FormatVersion *uint64 `json:"format_version"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil || probe.FormatVersion == nil {
		corrupt(f, "control binding without format_version")
		return false
	}
	if *probe.FormatVersion > 0xffff {
		unsupported(f, fmt.Sprintf("control binding version %d", *probe.FormatVersion))
		return false
	}
	f.Major = uint16(*probe.FormatVersion)
	if *probe.FormatVersion < 1 || *probe.FormatVersion > newest || !r.Caps.Has(V1) {
		unsupported(f, fmt.Sprintf("control binding version %d", *probe.FormatVersion))
		return false
	}
	if err := strict(raw, v); err != nil || *version != *probe.FormatVersion {
		corrupt(f, "control binding schema")
		return false
	}
	f.Family = compat.FamilyLegacy
	return true
}

func bindingIdentity(f *Finding, cluster, node string, r Reader) {
	c, e1 := fsapi.ParseUUID(cluster)
	n, e2 := fsapi.ParseUUID(node)
	switch {
	case e1 != nil || e2 != nil || !c.Valid() || !n.Valid():
		corrupt(f, "control binding identity")
	case r.Cluster.Valid() && c != r.Cluster:
		f.Outcome, f.Detail = compat.OutcomeForeign, "cluster "+c.String()+", configured "+r.Cluster.String()
	case r.Node.Valid() && n != r.Node:
		f.Outcome, f.Detail = compat.OutcomeForeign, "node "+n.String()+", configured "+r.Node.String()
	default:
		f.Outcome, f.Detail = compat.OutcomeSupported, "cluster "+c.String()+" node "+n.String()
	}
}
