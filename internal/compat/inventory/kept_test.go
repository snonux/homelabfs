package inventory_test

import (
	"encoding/binary"
	"os"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/compat"
	"git.buetow.org/homelabfs/internal/compat/inventory"
	"git.buetow.org/homelabfs/internal/compat/simtest"
)

func kept(t *testing.T, name string, raw []byte, caps inventory.Capabilities) inventory.Finding {
	t.Helper()
	dir := t.TempDir()
	if err := simtest.WriteFile(dir, name, raw); err != nil {
		t.Fatal(err)
	}
	f, err := inventory.ClassifyKept(os.DirFS(dir), name, caps)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// Each kind of file is taken in the versions that this build reads, and in no other.
func TestKeptVersions(t *testing.T) {
	narrow := func(mark string, major, minor uint16) []byte {
		return append(binary.BigEndian.AppendUint16(binary.BigEndian.AppendUint16([]byte(mark), major), minor), make([]byte, 20)...)
	}
	wide := func(mark string, v uint32) []byte {
		return append(binary.BigEndian.AppendUint32([]byte(mark), v), make([]byte, 20)...)
	}
	mixed := narrow("HFSNOBJ\x00", 3, 5)
	mixed[13] = 2 // the kind of a manifest
	yes, no := compat.OutcomeSupported, compat.OutcomeUnsupportedVersion
	for name, x := range map[string]struct {
		raw  []byte
		want compat.Outcome
	}{
		"ask 1.2":               {narrow("HFSNASK\x00", 1, 2), yes},
		"ask 1.3":               {narrow("HFSNASK\x00", 1, 3), no},
		"ask 2.0":               {narrow("HFSNASK\x00", 2, 0), no},
		"manifest 3.0":          {narrow("HFSNOBJ\x00", 3, 0), yes},
		"mixed manifest 3.5":    {mixed, yes},
		"authority 3.5":         {narrow("HFSNOBJ\x00", 3, 5), no},
		"manifest 3.6":          {narrow("HFSNOBJ\x00", 3, 6), no},
		"baseline 1":            {wide("HFSNBASE", 1), yes},
		"baseline 4":            {wide("HFSNBASE", 4), yes},
		"baseline 5":            {wide("HFSNBASE", 5), no},
		"baseline 0":            {wide("HFSNBASE", 0), no},
		"baseline 65537":        {wide("HFSNBASE", 1<<16+1), no},
		"intent of a trim":      {wide("HFSNRCLM", 1), yes},
		"later intent":          {wide("HFSNRCLM", 2), no},
		"archive":               {wide("HFSNARCH", 1), yes},
		"stage":                 {wide("HFSNSTGI", 1), yes},
		"end of a stage":        {wide("HFSNSTGD", 1), yes},
		"pointer to a stage":    {wide("HFSNROOT", 1), yes},
		"operations":            {wide("HFSOPER\x01", 0), yes},
		"later operations":      {wide("HFSOPER\x02", 0), no},
		"evidence 2":            {wide("HFSTAKE\x02", 0), yes},
		"evidence 1":            {wide("HFSTAKE\x01", 0), no},
		"evidence 4":            {wide("HFSTAKE\x04", 0), yes},
		"evidence 5":            {wide("HFSTAKE\x05", 0), no},
		"evidence 5, cut":       {[]byte("HFSTAKE\x05\x00"), no},
		"frames 3":              {narrow("HFSNREC\x00", 3, 0), yes},
		"frames 4":              {narrow("HFSNREC\x00", 4, 0), no},
		"a mark of nobody":      {wide("HFSNEWX\x00", 1), no},
		"ends within its mark":  {[]byte("HFSNB"), yes},
		"ends before a version": {[]byte("HFSNBASE\x00\x00"), yes},
		"nothing":               {nil, yes},
		"text":                  {[]byte(`{"version":9,"what":"only its owner knows"}`), yes},
		"base 1":                {[]byte("HOMELABFS-SUCCESSOR-BASE/1\n....."), yes},
		"base 2":                {[]byte("HOMELABFS-SUCCESSOR-BASE/2\n....."), no},
		"base 10":               {[]byte("HOMELABFS-SUCCESSOR-BASE/10\n...."), no},
	} {
		if f := kept(t, "file", x.raw, normal3); f.Outcome != x.want || f.Surface != inventory.SurfaceKept {
			t.Errorf("%s: %v", name, f)
		}
		if f := kept(t, "file", x.raw, v1Only); f.Outcome != no {
			t.Errorf("%s with a reader of v1: %v", name, f)
		}
	}
}

func TestKeptSeal(t *testing.T) {
	g := goldens(t)
	framed := func(frames ...[]byte) (out []byte) {
		for _, f := range frames {
			out = append(binary.BigEndian.AppendUint32(out, uint32(len(f))), f...) //nolint:gosec // of this test
		}
		return out
	}
	whole := framed(g.Normal3Frames[0], g.Normal3Frames[1])
	for name, x := range map[string]struct {
		raw  []byte
		want compat.Outcome
	}{
		"two frames":     {whole, compat.OutcomeSupported},
		"cut":            {whole[:len(whole)-1], compat.OutcomeCorrupt},
		"cut in a size":  {append(whole[:len(whole):len(whole)], 0, 0), compat.OutcomeCorrupt},
		"damaged":        {framed(flipLast(g.Normal3Frames[0])), compat.OutcomeCorrupt},
		"a later format": {framed(g.Normal3Frames[0], patched(g.Normal3Frames[1], 8, 4)), compat.OutcomeUnsupportedVersion},
	} {
		if f := kept(t, "a.seal", x.raw, normal3); f.Outcome != x.want {
			t.Errorf("%s: %v", name, f)
		}
	}
}

// What a cut leaves is taken only with TakesCutEnd, and never if it could be something else.
func TestCutEnds(t *testing.T) {
	g, id := goldens(t), simtest.NewIdentity(31)
	frame, own := g.Normal3Frames[0], simtest.OriginDir(id)
	record := `{"format_version":1,"cluster_uuid":"`
	start := "incarnations/" + id.Node.String() + ".json"
	for name, x := range map[string]struct {
		file string
		raw  []byte
		cut  compat.Outcome // with TakesCutEnd; without it each is CORRUPT or, for a later version, UNSUPPORTED
	}{
		"nothing":                  {own + "/s00000000000000000001.hfsn", nil, compat.OutcomeSupported},
		"5 bytes":                  {own + "/s00000000000000000001.hfsn", frame[:5], compat.OutcomeSupported},
		"20 bytes":                 {own + "/s00000000000000000001.hfsn", frame[:20], compat.OutcomeSupported},
		"all but one":              {own + "/s00000000000000000001.hfsn", frame[:len(frame)-1], compat.OutcomeSupported},
		"behind a whole one":       {own + "/s00000000000000000001.hfsn", append(frame[:len(frame):len(frame)], frame[:30]...), compat.OutcomeCorrupt},
		"damaged":                  {own + "/s00000000000000000001.hfsn", flipLast(frame), compat.OutcomeCorrupt},
		"cut in a later version":   {own + "/s00000000000000000001.hfsn", patched(frame, 8, 4)[:30], compat.OutcomeCorrupt},
		"of something else":        {own + "/s00000000000000000001.hfsn", []byte("HFSX"), compat.OutcomeCorrupt},
		"a seal":                   {own + "/x00000000000000000001.seal", []byte("HFSNSE"), compat.OutcomeSupported},
		"set aside, empty":         {evidenceDir(id, "torn-evidence") + "/s00000000000000000009.ab.partial", nil, compat.OutcomeSupported},
		"set aside, a seal":        {evidenceDir(id, "torn-evidence") + "/x00000000000000000009.ab.partial", []byte("HFSNSEAL\x00\x00"), compat.OutcomeSupported},
		"set aside, a note":        {evidenceDir(id, "torn-evidence") + "/s00000000000000000009.ab.json", []byte(`{"version":1}`), compat.OutcomeSupported},
		"set aside, a later major": {evidenceDir(id, "torn-evidence") + "/s00000000000000000009.ab.partial", patched(frame, 8, 4)[:30], compat.OutcomeUnsupportedVersion},
		"set aside, damaged":       {evidenceDir(id, "divergent-evidence") + "/s00000000000000000009.hfsn", flipLast(frame), compat.OutcomeSupported},
		"a start, nothing":         {start, nil, compat.OutcomeSupported},
		"a start, cut":             {start, []byte(record), compat.OutcomeSupported},
		"a start, later and cut":   {start, []byte(`{"format_version":2,"clu`), compat.OutcomeCorrupt},
		"a start without an ID":    {"incarnations/x.json", nil, compat.OutcomeCorrupt},
		"the binding, never in it": {"cluster.json", nil, compat.OutcomeCorrupt},
	} {
		dir := t.TempDir()
		if err := simtest.WriteFile(dir, x.file, x.raw); err != nil {
			t.Fatal(err)
		}
		r := reader(id, normal3)
		if f := find(walk(t, dir, r), x.file); f.Outcome == compat.OutcomeSupported {
			t.Errorf("%s, without TakesCutEnd: %v", name, f)
		}
		r.TakesCutEnd = true
		if f := find(walk(t, dir, r), x.file); f.Outcome != x.cut {
			t.Errorf("%s: %v", name, f)
		}
		if strings.Contains(x.file, "-evidence") && x.cut == compat.OutcomeSupported {
			r.Volume = simtest.NewIdentity(32).Volume
			if f := find(walk(t, dir, r), x.file); f.Outcome != compat.OutcomeForeign {
				t.Errorf("%s, of another volume: %v", name, f)
			}
		}
	}
}
