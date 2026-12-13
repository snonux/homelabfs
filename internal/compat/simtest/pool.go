// Package simtest implements simulator scenario M03 of docs/spec/Simulation.md
// (EM09, rr3): three simulated nodes with different capability sets over real
// pool directories, using the EM08 negotiation package and the EM09 on-disk
// inventory. It is simulator evidence only, never lab evidence. The pool
// builders below are shared with the inventory tests.
package simtest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/emergency"
)

// Goldens are the committed codec fixtures the pools are built from. Each
// slice holds complete frames or objects of exactly one family.
type Goldens struct {
	V1Frames      [][]byte // HFSJREC 1.0
	Normal3Frames [][]byte // HFSNREC 3.x
	E2Frames      [][]byte // HFSJREC 2.0
	E2Objects     [][]byte // HFS2OBJ 2.0 and 2.1
	Normal3Object [][]byte // HFSNOBJ 3.0
}

// Golden file names, relative to internal/journal.
var (
	v1Golden      = []string{"record/testdata/open.hex", "record/testdata/write_candidate.hex", "record/testdata/seal.hex"}
	normal3Golden = []string{"record/testdata/normal3_open.hex", "record/testdata/normal3_forwarded_report.hex",
		"record/testdata/normal3_lifetime_report.hex", "record/testdata/normal3_replica_policy.hex",
		"record/testdata/normal3_source_release.hex", "record/testdata/normal3_transition_manifest.hex"}
	e2FrameGolden = []string{"emergency/testdata/e_commit.hex", "emergency/testdata/e_protect.hex",
		"emergency/testdata/e_abort_candidate.hex", "emergency/testdata/e_checkpoint.hex",
		"emergency/testdata/e_checkpoint_protect.hex"}
	e2ObjectGolden = []string{"emergency/testdata/emergency_object.hex", "emergency/testdata/approval_object.hex",
		"emergency/testdata/control/control_object.hex", "emergency/testdata/control/plan21_object.hex"}
	normal3ObjectGolden = []string{"record/testdata/normal3_closure_checkpoint.hex", "emergency/testdata/v21/normal3_authority_object.hex"}
)

// LoadGoldens reads the fixtures below journalDir (the internal/journal
// directory).
func LoadGoldens(journalDir string) (Goldens, error) {
	var g Goldens
	for _, set := range []struct {
		dst   *[][]byte
		names []string
	}{{&g.V1Frames, v1Golden}, {&g.Normal3Frames, normal3Golden}, {&g.E2Frames, e2FrameGolden},
		{&g.E2Objects, e2ObjectGolden}, {&g.Normal3Object, normal3ObjectGolden}} {
		for _, n := range set.names {
			b, err := ReadHex(filepath.Join(journalDir, filepath.FromSlash(n)))
			if err != nil {
				return g, err
			}
			*set.dst = append(*set.dst, b)
		}
	}
	return g, nil
}

// ReadHex reads one lowercase-hex fixture file.
func ReadHex(path string) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	b, err := hex.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return b, nil
}

// Identity names the cluster, node and volume one store belongs to.
type Identity struct {
	Cluster, Node, Volume, Root fsapi.UUID
}

// NewIdentity derives a deterministic identity from a seed byte.
func NewIdentity(seed byte) Identity {
	u := func(k byte) fsapi.UUID {
		var x fsapi.UUID
		for i := range x {
			x[i] = seed ^ k ^ byte(i)
		}
		x[6] = x[6]&0x0f | 0x40
		x[8] = x[8]&0x3f | 0x80
		return x
	}
	return Identity{Cluster: u(0x11), Node: u(0x22), Volume: u(0x33), Root: u(0x44)}
}

// StoreMarker returns the exact format.json bytes for one role and version.
func StoreMarker(id Identity, role string, major, minor uint16) []byte {
	return jsonLine(map[string]any{"magic": "HOMELABFS-STORE", "major": major, "minor": minor, "role": role,
		"volume_uuid": id.Volume.String(), "root_object_id": map[string]string{"home_uuid": id.Volume.String(), "allocation_uuid": id.Root.String()}})
}

// ClusterBinding returns control cluster.json bytes.
func ClusterBinding(id Identity) []byte {
	return jsonLine(map[string]any{"format_version": 1, "cluster_id": id.Cluster.String(), "node_id": id.Node.String()})
}

func jsonLine(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err) // maps of strings and integers always marshal
	}
	return append(b, '\n')
}

// WriteV1Unit writes an untouched v1 unit below dir: both store markers, one
// storage checkpoint with CURRENT, one v1 owner segment of the v1 goldens and
// the control binding.
func WriteV1Unit(dir string, id Identity, g Goldens) error {
	ckpt := NewIdentity(0x5a).Root.String()
	files := map[string][]byte{
		"data/format.json":                           StoreMarker(id, "data", 1, 0),
		"journal/format.json":                        StoreMarker(id, "journal", 1, 0),
		"data/checkpoints/" + ckpt + "/catalog.json": jsonLine(map[string]any{"magic": "HOMELABFS-CATALOG", "major": 1, "minor": 0}),
		"data/checkpoints/" + ckpt + "/manifest.json": jsonLine(map[string]any{"magic": "HOMELABFS-MANIFEST", "major": 1, "minor": 0,
			"checkpoint_uuid": ckpt, "volume_uuid": id.Volume.String()}),
		"data/CURRENT":         jsonLine(map[string]any{"magic": "HOMELABFS-CURRENT", "major": 1, "checkpoint_uuid": ckpt}),
		"control/cluster.json": ClusterBinding(id),
		v1SegmentPath(id):      concat(g.V1Frames),
	}
	return writeFiles(dir, files)
}

func v1SegmentPath(id Identity) string {
	// A closed segment is named <first>-<last>.hfj (segment/recovery.go).
	return fmt.Sprintf("journal/segments/%s/%s/%s/e%020d/owner/%020d-%020d.hfj", id.Volume, id.Root, id.Node, 1, 1, 3)
}

// OriginDir is the normal3 origin-v3 stream directory of id below journal/.
func OriginDir(id Identity) string {
	return fmt.Sprintf("journal/origin-v3/%s/%s/%s/%s/e%020d/%s/%s", id.Cluster, id.Volume, id.Root, id.Node, 1, id.Node, id.Root)
}

// WriteNormal3Unit writes a normal3 unit below dir: v1-schema store markers,
// one origin-v3 frame file per normal3 golden, and the control binding.
func WriteNormal3Unit(dir string, id Identity, g Goldens) error {
	files := map[string][]byte{
		"data/format.json":     StoreMarker(id, "data", 1, 0),
		"journal/format.json":  StoreMarker(id, "journal", 1, 0),
		"control/cluster.json": ClusterBinding(id),
	}
	for i, f := range g.Normal3Frames {
		files[fmt.Sprintf("%s/s%020d.hfsn", OriginDir(id), i+1)] = f
	}
	return writeFiles(dir, files)
}

// WriteE2Unit writes an emergency 2.0 unit below dir: major-2 store markers,
// a /v2/ segment of the E2 frame goldens, a kind-10 manifest.hfs and an
// HFS2PTR CURRENT naming a kind-19 object.
func WriteE2Unit(dir string, id Identity, g Goldens) error {
	manifest, err := emergency.EncodeObject(emergency.KindCheckpoint, []byte("test-double kind-10 payload"))
	if err != nil {
		return err
	}
	ptr, err := emergency.EncodePointer(emergency.ObjectRef{Kind: emergency.KindPublication, Length: 64, SHA256: sha256.Sum256([]byte("kind-19"))})
	if err != nil {
		return err
	}
	files := map[string][]byte{
		"data/format.json":    StoreMarker(id, "data", 2, 0),
		"journal/format.json": StoreMarker(id, "journal", 2, 0),
		"data/checkpoints/" + id.Root.String() + "/manifest.hfs": manifest,
		"data/CURRENT":         ptr,
		"control/cluster.json": ClusterBinding(id),
		fmt.Sprintf("journal/segments/v2/%s/%s/%s/e%020d/owner/%020d-%020d.hfj", id.Volume, id.Root, id.Node, 1, 1, 5): concat(g.E2Frames),
	}
	return writeFiles(dir, files)
}

func concat(frames [][]byte) []byte {
	var out []byte
	for _, f := range frames {
		out = append(out, f...)
	}
	return out
}

// WriteFile replaces one file below dir; a test uses it to inject a marker.
func WriteFile(dir, rel string, b []byte) error { return writeFiles(dir, map[string][]byte{rel: b}) }

func writeFiles(dir string, files map[string][]byte) error {
	for rel, b := range files {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(p, b, 0o600); err != nil {
			return err
		}
	}
	return nil
}

// Hashes maps every regular file below dir (slash path) to its SHA-256.
// Directories are listed with an empty digest so a created or removed
// directory changes the map too.
func Hashes(dir string) (map[string]string, error) {
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			out[rel+"/"] = ""
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(b)
		out[rel] = hex.EncodeToString(sum[:])
		return nil
	})
	return out, err
}

// DiffHashes lists every path whose digest differs between a and b.
func DiffHashes(a, b map[string]string) []string {
	var diff []string
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			diff = append(diff, k)
		}
	}
	for k := range b {
		if _, ok := a[k]; !ok {
			diff = append(diff, k)
		}
	}
	sort.Strings(diff)
	return diff
}
