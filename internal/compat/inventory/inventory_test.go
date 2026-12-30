package inventory_test

import (
	"encoding/binary"
	"hash/crc32"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/compat"
	"git.buetow.org/homelabfs/internal/compat/inventory"
	"git.buetow.org/homelabfs/internal/compat/simtest"
)

const journalDir = "../../journal"

func goldens(t *testing.T) simtest.Goldens {
	t.Helper()
	g, err := simtest.LoadGoldens(journalDir)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

var (
	v1Only  = inventory.V1
	normal3 = inventory.V1 | inventory.Normal3
	allCaps = inventory.V1 | inventory.Normal3 | inventory.E2
)

func walk(t *testing.T, dir string, r inventory.Reader) inventory.Report {
	t.Helper()
	before, err := simtest.Hashes(dir)
	if err != nil {
		t.Fatal(err)
	}
	rep, err := inventory.Walk(os.DirFS(dir), r)
	if err != nil {
		t.Fatal(err)
	}
	after, err := simtest.Hashes(dir)
	if err != nil {
		t.Fatal(err)
	}
	if d := simtest.DiffHashes(before, after); len(d) != 0 {
		t.Fatalf("walk changed %v", d)
	}
	return rep
}

func reader(id simtest.Identity, caps inventory.Capabilities) inventory.Reader {
	return inventory.Reader{Caps: caps, Cluster: id.Cluster, Node: id.Node, Volume: id.Volume}
}

func surfaces(rep inventory.Report) map[string]int {
	m := map[string]int{}
	for _, f := range rep.Findings {
		m[f.Surface]++
	}
	return m
}

func dump(t *testing.T, rep inventory.Report) {
	t.Helper()
	for _, f := range rep.Findings {
		t.Log(f)
	}
}

func TestV1UnitSupportedByEveryReader(t *testing.T) {
	g, id, dir := goldens(t), simtest.NewIdentity(1), t.TempDir()
	if err := simtest.WriteV1Unit(dir, id, g); err != nil {
		t.Fatal(err)
	}
	for _, caps := range []inventory.Capabilities{v1Only, normal3, allCaps} {
		rep := walk(t, dir, reader(id, caps))
		if !rep.Supported() {
			dump(t, rep)
			t.Fatalf("caps %d: v1 unit not supported", caps)
		}
		want := map[string]int{"S2": 1, "S14": 2, "S16": 1, "S17": 1, "S18": 1, "S27": 1}
		for s, n := range want {
			if surfaces(rep)[s] != n {
				dump(t, rep)
				t.Fatalf("caps %d: surface %s seen %d times, want %d", caps, s, surfaces(rep)[s], n)
			}
		}
	}
}

func TestNormal3UnitNeedsNormal3Reader(t *testing.T) {
	g, id, dir := goldens(t), simtest.NewIdentity(2), t.TempDir()
	if err := simtest.WriteNormal3Unit(dir, id, g); err != nil {
		t.Fatal(err)
	}
	rep := walk(t, dir, reader(id, v1Only))
	refused := rep.Refusals()
	if len(refused) != len(g.Normal3Frames) {
		dump(t, rep)
		t.Fatalf("v1 reader refused %d files, want %d origin-v3 frame files", len(refused), len(g.Normal3Frames))
	}
	for _, f := range refused {
		if f.Outcome != compat.OutcomeUnsupportedVersion || f.Surface != "S6" || f.Family != compat.FamilyNormal || f.Major != 3 {
			t.Fatalf("v1 reader: %v", f)
		}
	}
	for _, caps := range []inventory.Capabilities{normal3, allCaps} {
		if rep := walk(t, dir, reader(id, caps)); !rep.Supported() {
			dump(t, rep)
			t.Fatalf("caps %d refused the normal3 unit", caps)
		}
	}
}

func TestE2UnitNeedsE2Reader(t *testing.T) {
	g, id, dir := goldens(t), simtest.NewIdentity(3), t.TempDir()
	if err := simtest.WriteE2Unit(dir, id, g); err != nil {
		t.Fatal(err)
	}
	rep := walk(t, dir, reader(id, normal3))
	want := map[string]bool{"data/format.json": true, "journal/format.json": true, "data/CURRENT": true}
	for _, f := range rep.Refusals() {
		if f.Outcome != compat.OutcomeUnsupportedVersion {
			t.Fatalf("normal3 reader: %v", f)
		}
		delete(want, f.Path)
		if strings.HasSuffix(f.Path, "manifest.hfs") || strings.Contains(f.Path, "segments/v2/") {
			want["seen "+f.Surface] = false
		}
	}
	if len(want) != 2 {
		dump(t, rep)
		t.Fatalf("normal3 reader: unexpected refusal set, leftover %v", want)
	}
	if rep.Supported() {
		t.Fatal("normal3 reader accepted an E2 unit")
	}
	if rep := walk(t, dir, reader(id, allCaps)); !rep.Supported() {
		dump(t, rep)
		t.Fatal("E2 reader refused the E2 unit")
	}
}

func TestForeignIdentity(t *testing.T) {
	g, id, dir := goldens(t), simtest.NewIdentity(4), t.TempDir()
	if err := simtest.WriteV1Unit(dir, id, g); err != nil {
		t.Fatal(err)
	}
	if err := simtest.WriteNormal3Unit(filepath.Join(dir, "n3"), id, g); err != nil {
		t.Fatal(err)
	}
	other := simtest.NewIdentity(9)
	r := reader(id, normal3)
	r.Volume = other.Volume
	for _, f := range walk(t, dir, r).Findings {
		volumeBound := f.Surface == "S14" || f.Surface == "S17" || f.Surface == "S2" || f.Surface == "S6"
		if volumeBound != (f.Outcome == compat.OutcomeForeign) {
			t.Fatalf("foreign volume: %v", f)
		}
	}
	r = reader(id, normal3)
	r.Cluster = other.Cluster
	for _, f := range walk(t, dir, r).Findings {
		clusterBound := f.Surface == "S27" || f.Surface == "S6"
		if clusterBound != (f.Outcome == compat.OutcomeForeign) {
			t.Fatalf("foreign cluster: %v", f)
		}
	}
}

// refreshCRC recomputes the trailing CRC32C of one complete frame.
func refreshCRC(b []byte) []byte {
	binary.BigEndian.PutUint32(b[len(b)-4:], crc32.Checksum(b[:len(b)-4], crc32.MakeTable(crc32.Castagnoli)))
	return b
}

func patched(b []byte, off int, v uint16) []byte {
	c := append([]byte(nil), b...)
	binary.BigEndian.PutUint16(c[off:], v)
	return refreshCRC(c)
}

type negativeCase struct {
	name string
	caps inventory.Capabilities
	path string
	data []byte
	want compat.Outcome
}

func negativeCases(g simtest.Goldens, id simtest.Identity) []negativeCase {
	seg := "journal/segments/" + id.Volume.String() + "/g/c/e1/owner/1.seg"
	origin := simtest.OriginDir(id) + "/s1.hfsn"
	unsupported, corrupt := compat.OutcomeUnsupportedVersion, compat.OutcomeCorrupt
	return []negativeCase{
		{"store marker 2.0 without E2", normal3, "data/format.json", simtest.StoreMarker(id, "data", 2, 0), unsupported},
		{"store marker 2.1", allCaps, "data/format.json", simtest.StoreMarker(id, "data", 2, 1), unsupported},
		{"store marker 3.0 without Store3", allCaps, "data/format.json", simtest.StoreMarker(id, "data", 3, 0), unsupported},
		{"store marker 3.1", allCaps | inventory.Store3, "data/format.json", simtest.StoreMarker(id, "data", 3, 1), unsupported},
		{"store marker 9.0", allCaps, "data/format.json", simtest.StoreMarker(id, "data", 9, 0), unsupported},
		{"store marker 1.1", allCaps, "data/format.json", simtest.StoreMarker(id, "data", 1, 1), unsupported},
		{"truncated store marker", allCaps, "data/format.json", simtest.StoreMarker(id, "data", 1, 0)[:20], corrupt},
		{"store marker wrong role", allCaps, "data/format.json", simtest.StoreMarker(id, "journal", 1, 0), corrupt},
		{"store marker unknown field", allCaps, "data/format.json", []byte(`{"magic":"HOMELABFS-STORE","major":1,"minor":0,"x":1}`), corrupt},
		{"store marker wrong magic", allCaps, "data/format.json", []byte(`{"magic":"OTHER","major":1,"minor":0}`), corrupt},
		{"normal3 minor no kind defines", allCaps, origin, patched(g.Normal3Frames[0], 10, 9), unsupported},
		{"kind-1 frame labelled 3.1", allCaps, origin, patched(g.Normal3Frames[0], 10, 1), unsupported},
		{"kind-19 frame labelled 3.0", allCaps, origin, patched(g.Normal3Frames[0], 12, 19), unsupported},
		{"normal3 frame with bad CRC", allCaps, origin, append(append([]byte(nil), g.Normal3Frames[0][:len(g.Normal3Frames[0])-1]...), 0), corrupt},
		{"v1 frame below origin-v3", allCaps, origin, g.V1Frames[0], corrupt},
		{"normal3 frame below segments", allCaps, seg, g.Normal3Frames[0], corrupt},
		{"E2 frame below v1 segments", allCaps, seg, g.E2Frames[0], corrupt},
		{"HFSJREC major 7", allCaps, seg, patched(g.V1Frames[0], 8, 7), unsupported},
		{"E2 frame 2.5", allCaps, "journal/segments/v2/" + id.Volume.String() + "/g/c/e1/owner/1.seg", patched(g.E2Frames[0], 10, 5), unsupported},
		{"torn v1 segment", allCaps, seg, g.V1Frames[0][:100], corrupt},
		{"empty segment", allCaps, seg, nil, corrupt},
		{"refusal stops the scan", allCaps, seg, append(append(append([]byte(nil), g.V1Frames[0]...), patched(g.V1Frames[1], 8, 7)...), "garbage"...), unsupported},
		{"unknown origin-v3 file", allCaps, origin, []byte("NOTAFRAMEATALL"), corrupt},
		{"private marker without normal3", v1Only, simtest.OriginDir(id) + "/seal", []byte("HFSNSEAL\x00\x00\x00\x01"), unsupported},
		{"HFS2PTR without E2", normal3, "data/CURRENT", append([]byte("HFS2PTR\x00"), make([]byte, 42)...), unsupported},
		{"HFS2PTR bad CRC", allCaps, "data/CURRENT", append([]byte("HFS2PTR\x00"), make([]byte, 42)...), corrupt},
		{"CURRENT garbage", allCaps, "data/CURRENT", []byte("garbage"), corrupt},
		{"CURRENT major 2", allCaps, "data/CURRENT", []byte(`{"magic":"HOMELABFS-CURRENT","major":2}`), unsupported},
		{"checkpoint-root CURRENT version 2", allCaps, "ckpt/CURRENT", []byte(`{"Version":2}`), unsupported},
		{"cluster binding version 3", allCaps, "control/cluster.json", []byte(`{"format_version":3,"cluster_id":"x","node_id":"y"}`), unsupported},
		{"cluster binding version 0", allCaps, "control/cluster.json", []byte(`{"format_version":0,"cluster_id":"x","node_id":"y"}`), unsupported},
		{"incarnation version 2", allCaps, "control/incarnations/" + id.Node.String() + ".json", []byte(`{"format_version":2,"cluster_id":"x","node_id":"y","incarnation_id":"z"}`), unsupported},
		{"cluster binding version 2 without v1", 0, "control/cluster.json", []byte(`{"format_version":2,"cluster_id":"x","node_id":"y"}`), unsupported},
		{"manifest.hfs of another kind", allCaps, "data/checkpoints/x/manifest.hfs", g.E2Objects[1], corrupt},
		{"manifest.hfs without E2", normal3, "data/checkpoints/x/manifest.hfs", g.E2Objects[0], unsupported},
	}
}

func TestNegativeMarkers(t *testing.T) {
	id := simtest.NewIdentity(5)
	for _, tc := range negativeCases(goldens(t), id) {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := simtest.WriteFile(dir, tc.path, tc.data); err != nil {
				t.Fatal(err)
			}
			rep := walk(t, dir, reader(id, tc.caps))
			if len(rep.Findings) != 1 || rep.Findings[0].Outcome != tc.want || rep.Findings[0].Path != tc.path {
				dump(t, rep)
				t.Fatalf("want one %s finding for %s", inventory.OutcomeName(tc.want), tc.path)
			}
			if tc.name == "refusal stops the scan" && !strings.HasPrefix(rep.Findings[0].Detail, "frame 1:") {
				t.Fatalf("scan did not stop at frame 1: %v", rep.Findings[0])
			}
		})
	}
}

func TestDisagreeingStorePairIsCorrupt(t *testing.T) {
	g, id, dir := goldens(t), simtest.NewIdentity(6), t.TempDir()
	if err := simtest.WriteV1Unit(dir, id, g); err != nil {
		t.Fatal(err)
	}
	other := id
	other.Root = simtest.NewIdentity(7).Root
	if err := simtest.WriteFile(dir, "journal/format.json", simtest.StoreMarker(other, "journal", 1, 0)); err != nil {
		t.Fatal(err)
	}
	refused := walk(t, dir, reader(id, v1Only)).Refusals()
	if len(refused) != 1 || refused[0].Path != "journal/format.json" || refused[0].Outcome != compat.OutcomeCorrupt {
		t.Fatalf("refusals %v", refused)
	}
}

func TestSymlinkIsNotFollowed(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(t.TempDir(), "format.json")
	if err := os.WriteFile(target, simtest.StoreMarker(simtest.NewIdentity(8), "data", 1, 0), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "data"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, "data", "format.json")); err != nil {
		t.Fatal(err)
	}
	rep := walk(t, dir, inventory.Reader{Caps: allCaps})
	if len(rep.Findings) != 1 || rep.Findings[0].Outcome != compat.OutcomeCorrupt || rep.Findings[0].Surface != "-" {
		t.Fatalf("symlink: %v", rep.Findings)
	}
}

func TestEmptyRootIsNotSupported(t *testing.T) {
	if rep := walk(t, t.TempDir(), inventory.Reader{Caps: allCaps}); rep.Supported() || len(rep.Findings) != 0 {
		t.Fatalf("empty root: %v", rep.Findings)
	}
}

// Version 2 of the binding (cluster.Lifetime.MarkPhaseSlots) is supported, and its identity is
// compared as that of version 1.
func TestMarkedClusterBinding(t *testing.T) {
	id := simtest.NewIdentity(7)
	dir := t.TempDir()
	marked := strings.Replace(string(simtest.ClusterBinding(id)), `"format_version":1`, `"format_version":2`, 1)
	if err := os.WriteFile(filepath.Join(dir, "cluster.json"), []byte(marked), 0o600); err != nil {
		t.Fatal(err)
	}
	other := id
	other.Node = id.Volume
	for name, c := range map[string]struct {
		id   simtest.Identity
		want compat.Outcome
	}{"own": {id, compat.OutcomeSupported}, "another node's": {other, compat.OutcomeForeign}} {
		rep := walk(t, dir, reader(c.id, normal3))
		if len(rep.Findings) != 1 || rep.Findings[0].Outcome != c.want || rep.Findings[0].Major != 2 {
			t.Errorf("%s: %+v", name, rep.Findings)
		}
	}
}
