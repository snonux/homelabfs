package inventory_test

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/compat"
	"git.buetow.org/homelabfs/internal/compat/inventory"
	"git.buetow.org/homelabfs/internal/compat/simtest"
)

// evidenceDir mirrors OriginDir below one evidence tree, as
// segment.TornEvidenceDirectory and the divergent-suffix quarantine do.
func evidenceDir(id simtest.Identity, tree string) string {
	return strings.Replace(simtest.OriginDir(id), "origin-v3/", "origin-v3/"+tree+"/", 1)
}

// TestOriginAnchorIsPrivateMarker is review round 1 blocking item 1: an
// origin anchor (HFSNANCH, written by OriginSource resync and retention trim)
// is a normal3 private marker, not an unknown file.
func TestOriginAnchorIsPrivateMarker(t *testing.T) {
	g, id, dir := goldens(t), simtest.NewIdentity(20), t.TempDir()
	if err := simtest.WriteNormal3Unit(dir, id, g); err != nil {
		t.Fatal(err)
	}
	anchor := simtest.OriginDir(id) + "/a00000000000000000001.anchor"
	if err := simtest.WriteFile(dir, anchor, append([]byte("HFSNANCH"), make([]byte, 338)...)); err != nil {
		t.Fatal(err)
	}
	rep := walk(t, dir, reader(id, normal3))
	if !rep.Supported() {
		dump(t, rep)
		t.Fatal("normal3 unit with an origin anchor is not supported")
	}
	if f := find(rep, anchor); f.Surface != inventory.SurfaceNormal3Private || f.Family != compat.FamilyNormal {
		t.Fatalf("anchor finding %v", f)
	}
	if f := find(walk(t, dir, reader(id, v1Only)), anchor); f.Outcome != compat.OutcomeUnsupportedVersion {
		t.Fatalf("v1 reader on anchor: %v", f)
	}
}

func find(rep inventory.Report, path string) inventory.Finding {
	for _, f := range rep.Findings {
		if f.Path == path {
			return f
		}
	}
	return inventory.Finding{}
}

// TestPrivateMarkersSupported covers the SUPPORTED branch for every private
// magic below origin-v3.
func TestPrivateMarkersSupported(t *testing.T) {
	id := simtest.NewIdentity(21)
	for i, magic := range []string{"HFSNSEAL", "HFSNEXA\x00", "HFSNANCH", "HFSNRCLM", "HFSNSTGI", "HFSNSTGD", "HFSNROOT", "HFSNPRM\x00", "HFSNPRC\x00"} {
		dir := t.TempDir()
		p := simtest.OriginDir(id) + "/m" + string(rune('a'+i))
		if err := simtest.WriteFile(dir, p, []byte(magic+"\x00\x00\x00\x01")); err != nil {
			t.Fatal(err)
		}
		rep := walk(t, dir, reader(id, normal3))
		if len(rep.Findings) != 1 || rep.Findings[0].Outcome != compat.OutcomeSupported || rep.Findings[0].Surface != inventory.SurfaceNormal3Private {
			t.Fatalf("%q: %v", magic, rep.Findings)
		}
	}
}

// TestTornEvidenceIsPreserved is review round 1 blocking item 2: a
// torn-evidence .partial file, which segment recovery renames out of the
// stream, is torn by definition and must not close the store.
func TestTornEvidenceIsPreserved(t *testing.T) {
	g, id, dir := goldens(t), simtest.NewIdentity(22), t.TempDir()
	if err := simtest.WriteNormal3Unit(dir, id, g); err != nil {
		t.Fatal(err)
	}
	partial := evidenceDir(id, "torn-evidence") + "/s00000000000000000009.ab.partial"
	if err := simtest.WriteFile(dir, partial, g.Normal3Frames[0][:40]); err != nil {
		t.Fatal(err)
	}
	rep := walk(t, dir, reader(id, normal3))
	if !rep.Supported() {
		dump(t, rep)
		t.Fatal("normal3 unit with torn evidence is not supported")
	}
	if f := find(rep, partial); f.Surface != inventory.SurfaceNormal3Evidence || f.Major != 3 {
		t.Fatalf("torn evidence finding %v", f)
	}
	if f := find(walk(t, dir, reader(id, v1Only)), partial); f.Outcome != compat.OutcomeUnsupportedVersion {
		t.Fatalf("v1 reader on torn evidence: %v", f)
	}
	other := reader(id, normal3)
	other.Volume = simtest.NewIdentity(23).Volume
	if f := find(walk(t, dir, other), partial); f.Outcome != compat.OutcomeForeign {
		t.Fatalf("foreign torn evidence: %v", f)
	}
}

func TestTornEvidenceNegatives(t *testing.T) {
	g, id := goldens(t), simtest.NewIdentity(24)
	partial := evidenceDir(id, "torn-evidence") + "/s00000000000000000009.ab.partial"
	cases := []struct {
		name string
		data []byte
		want compat.Outcome
	}{
		{"short prefix of the magic", []byte("HFSN"), compat.OutcomeSupported},
		{"magic only", []byte("HFSNREC\x00"), compat.OutcomeSupported},
		{"major 4", patched(g.Normal3Frames[0], 8, 4)[:30], compat.OutcomeUnsupportedVersion},
		{"v1 frame bytes", g.V1Frames[0][:60], compat.OutcomeCorrupt},
		{"wrong magic prefix", []byte("HFSX"), compat.OutcomeCorrupt},
		{"empty", nil, compat.OutcomeCorrupt},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := simtest.WriteFile(dir, partial, tc.data); err != nil {
				t.Fatal(err)
			}
			rep := walk(t, dir, reader(id, normal3))
			if len(rep.Findings) != 1 || rep.Findings[0].Outcome != tc.want {
				dump(t, rep)
				t.Fatalf("want %s", inventory.OutcomeName(tc.want))
			}
		})
	}
}

// TestDivergentEvidenceHoldsCompleteFrames: the divergent-suffix quarantine
// renames complete frames unchanged, so they are classified as frames.
func TestDivergentEvidenceHoldsCompleteFrames(t *testing.T) {
	g, id, dir := goldens(t), simtest.NewIdentity(25), t.TempDir()
	p := evidenceDir(id, "divergent-evidence") + "/s00000000000000000007.hfsn"
	if err := simtest.WriteFile(dir, p, g.Normal3Frames[1]); err != nil {
		t.Fatal(err)
	}
	if f := find(walk(t, dir, reader(id, normal3)), p); f.Outcome != compat.OutcomeSupported || f.Surface != inventory.SurfaceNormal3Origin {
		t.Fatalf("divergent evidence: %v", f)
	}
	if err := simtest.WriteFile(dir, p, g.Normal3Frames[1][:50]); err != nil {
		t.Fatal(err)
	}
	if f := find(walk(t, dir, reader(id, normal3)), p); f.Outcome != compat.OutcomeCorrupt {
		t.Fatalf("torn divergent evidence: %v", f)
	}
	// Review round 2: the quarantine also keeps the stream's torn final
	// frame, unchanged, as s<seq>.<sha>.partial (SuffixTornEvidencePath).
	// It is torn by definition, so only its prefix and major are checked.
	partial := evidenceDir(id, "divergent-evidence") + "/s00000000000000000003.ab.partial"
	for name, data := range map[string][]byte{"torn frame": g.Normal3Frames[0][:40], "magic prefix": g.Normal3Frames[0][:5]} {
		if err := simtest.WriteFile(dir, partial, data); err != nil {
			t.Fatal(err)
		}
		f := find(walk(t, dir, reader(id, normal3)), partial)
		if f.Outcome != compat.OutcomeSupported || f.Surface != inventory.SurfaceNormal3Evidence {
			t.Fatalf("divergent torn partial (%s): %v", name, f)
		}
	}
	if err := simtest.WriteFile(dir, partial, []byte("HFSX")); err != nil {
		t.Fatal(err)
	}
	if f := find(walk(t, dir, reader(id, normal3)), partial); f.Outcome != compat.OutcomeCorrupt {
		t.Fatalf("divergent partial with a wrong prefix: %v", f)
	}
}

func flipLast(b []byte) []byte {
	c := bytes.Clone(b)
	c[len(c)-1] ^= 0xff
	return c
}

func patched32(b []byte, off int, v uint32) []byte {
	c := bytes.Clone(b)
	binary.BigEndian.PutUint32(c[off:], v)
	return refreshCRC(c)
}

// TestE2EnvelopeNegatives kills the surviving E2 envelope mutants.
func TestE2EnvelopeNegatives(t *testing.T) {
	g := goldens(t)
	e2 := g.E2Frames[0]
	size := binary.BigEndian.Uint32(e2[24:])
	frames := map[string][]byte{
		"bad CRC32C":       flipLast(e2),
		"header length":    patched(e2, 12, 143),
		"nonzero flags":    patched32(e2, 16, 1),
		"body length":      patched32(e2, 24, size+1),
		"torn E2 envelope": e2[:100],
	}
	for name, b := range frames {
		if res := inventory.ClassifyFrame(inventory.E2, b); res.Outcome != compat.OutcomeCorrupt {
			t.Fatalf("%s: %+v", name, res)
		}
	}
	plan21 := g.E2Objects[3]
	if binary.BigEndian.Uint16(plan21[10:]) != 1 {
		t.Fatal("fixture 3 is not an HFS2OBJ 2.1 object")
	}
	objects := map[string][]byte{
		"2.1 bad CRC32C":      flipLast(plan21),
		"2.1 payload length":  patched32(plan21, 16, uint32(len(plan21))),
		"2.1 unknown kind":    patched(plan21, 12, 99),
		"2.1 nonzero reserve": patched(plan21, 14, 1),
		"2.0 bad CRC32C":      flipLast(g.E2Objects[0]),
	}
	for name, b := range objects {
		if res := inventory.ClassifyObject(inventory.E2, b); res.Outcome != compat.OutcomeCorrupt {
			t.Fatalf("%s: %+v", name, res)
		}
	}
	if res := inventory.ClassifyObject(inventory.E2, patched(plan21, 10, 2)); res.Outcome != compat.OutcomeUnsupportedVersion {
		t.Fatalf("HFS2OBJ 2.2: %+v", res)
	}
}

// TestTornAfterGoodFrame: a torn frame after a complete one is CORRUPT at
// frame 1, not a clean end.
func TestTornAfterGoodFrame(t *testing.T) {
	g, id := goldens(t), simtest.NewIdentity(26)
	cases := map[string][]byte{
		"journal/segments/" + id.Volume.String() + "/g/c/e1/owner/00000000000000000001-open.hfj": append(bytes.Clone(g.V1Frames[0]), g.V1Frames[1][:100]...),
		simtest.OriginDir(id) + "/s00000000000000000001.hfsn":                                    append(bytes.Clone(g.Normal3Frames[0]), g.Normal3Frames[1][:40]...),
	}
	for p, data := range cases {
		dir := t.TempDir()
		if err := simtest.WriteFile(dir, p, data); err != nil {
			t.Fatal(err)
		}
		rep := walk(t, dir, reader(id, normal3))
		if len(rep.Findings) != 1 || rep.Findings[0].Outcome != compat.OutcomeCorrupt || !strings.HasPrefix(rep.Findings[0].Detail, "frame 1:") {
			dump(t, rep)
			t.Fatalf("%s: want CORRUPT at frame 1", p)
		}
	}
}

// TestRemainingMarkers covers incarnation files, checkpoint-root manifests,
// storage manifests, oversized markers and the HFS2PTR control pointer.
func TestRemainingMarkers(t *testing.T) {
	id := simtest.NewIdentity(27)
	other := simtest.NewIdentity(28)
	inc := func(c simtest.Identity, incarnation string) []byte {
		return []byte(`{"format_version":1,"cluster_id":"` + c.Cluster.String() + `","node_id":"` + c.Node.String() + `","incarnation_id":"` + incarnation + `"}`)
	}
	manifest := func(v simtest.Identity) []byte {
		return []byte(`{"magic":"HOMELABFS-MANIFEST","major":1,"minor":0,"volume_uuid":"` + v.Volume.String() + `"}`)
	}
	supported, foreign := compat.OutcomeSupported, compat.OutcomeForeign
	unsupported, corrupt := compat.OutcomeUnsupportedVersion, compat.OutcomeCorrupt
	cases := []struct {
		name, path string
		data       []byte
		want       compat.Outcome
	}{
		{"incarnation", "control/incarnations/x.json", inc(id, id.Root.String()), supported},
		{"foreign incarnation", "control/incarnations/x.json", inc(other, id.Root.String()), foreign},
		{"incarnation bad id", "control/incarnations/x.json", inc(id, "nope"), corrupt},
		{"root manifest v1", "ckpt/manifest-x.json", []byte(`{"Version":1}`), supported},
		{"root manifest v2", "ckpt/manifest-x.json", []byte(`{"Version":2}`), unsupported},
		{"storage manifest", "data/checkpoints/x/manifest.json", manifest(id), supported},
		{"foreign storage manifest", "data/checkpoints/x/manifest.json", manifest(other), foreign},
		{"storage manifest 1.1", "data/checkpoints/x/manifest.json", []byte(`{"magic":"HOMELABFS-MANIFEST","major":1,"minor":1}`), unsupported},
		{"oversized store marker", "data/format.json", bytes.Repeat([]byte(" "), 4097), corrupt},
		{"control pointer kind 4", "control/CURRENT", controlPointer(t), supported},
		{"control pointer outside control", "data/CURRENT", controlPointer(t), corrupt},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := simtest.WriteFile(dir, tc.path, tc.data); err != nil {
				t.Fatal(err)
			}
			rep := walk(t, dir, reader(id, allCaps))
			if len(rep.Findings) != 1 || rep.Findings[0].Outcome != tc.want {
				dump(t, rep)
				t.Fatalf("want %s", inventory.OutcomeName(tc.want))
			}
		})
	}
}

func controlPointer(t *testing.T) []byte {
	t.Helper()
	b, err := simtest.ReadHex("../../journal/emergency/testdata/control/control_pointer.hex")
	if err != nil {
		t.Fatal(err)
	}
	return b
}
