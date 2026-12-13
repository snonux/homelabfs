package metrics

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/recovery"
)

var bridgeNow = time.Unix(1797000000, 0)

func reply(t *testing.T, vol [16]byte, st recovery.Status) Reply {
	t.Helper()
	text := mustExpose(t, VolumeInput{Volume: vol, Recovery: &st, Build: BuildInfo{Version: "v1", GoVersion: "go1.26.0"}}, &Drops{}, Config{})
	return Reply{Volume: vol, Exposition: text}
}

func TestMergeGolden(t *testing.T) {
	r1 := reply(t, volume, recovery.Status{Phase: recovery.Serving})
	r2 := reply(t, otherVol, recovery.Status{Phase: recovery.Reconciling, Hold: recovery.Waiting})
	file, rej, err := Merge(nodeA, []Reply{r2, r1}, bridgeNow)
	if err != nil || len(rej) != 0 {
		t.Fatalf("merge: %v %v", err, rej)
	}
	golden(t, "node-merged.prom", file)
	fams := mustParse(t, file)
	for _, f := range fams {
		for _, s := range f.Samples {
			if v, _ := labelValue(s.Labels, "node"); v != nodeA.String() {
				t.Fatalf("%s sample without node label: %v", f.Name, s.Labels)
			}
		}
	}
	if strings.Count(string(file), "# TYPE homelabfs_up ") != 1 {
		t.Fatal("one TYPE line per family")
	}
}

// TestTwoNodeFilesCollectTogether reproduces the node_exporter textfile
// collector: every *.prom file in DIR is parsed and re-emitted as one scrape,
// which must contain no duplicate (name, label set).
func TestTwoNodeFilesCollectTogether(t *testing.T) {
	dir := t.TempDir()
	fileA, _, err := Merge(nodeA, []Reply{
		reply(t, volume, recovery.Status{Phase: recovery.Serving}),
		reply(t, otherVol, recovery.Status{Phase: recovery.Serving}),
	}, bridgeNow)
	if err != nil {
		t.Fatal(err)
	}
	fileB, rej, err := Merge(nodeB, []Reply{{Volume: volume, Err: errors.New("deadline")}}, bridgeNow)
	if err != nil || len(rej) != 1 {
		t.Fatalf("failed reply must be reported: %v %v", rej, err)
	}
	for name, body := range map[string][]byte{BridgeFileName(nodeA): fileA, BridgeFileName(nodeB): fileB} {
		if err := os.WriteFile(filepath.Join(dir, name), body, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	paths, _ := filepath.Glob(filepath.Join(dir, "*.prom"))
	if len(paths) != 2 {
		t.Fatalf("files: %v", paths)
	}
	seen := map[string]bool{}
	types := map[string]Type{}
	for _, p := range paths {
		body, _ := os.ReadFile(p)
		for _, f := range mustParse(t, body) {
			if old, ok := types[f.Name]; ok && old != f.Type {
				t.Fatalf("%s: conflicting types across files", f.Name)
			}
			types[f.Name] = f.Type
			for _, s := range f.Samples {
				k := f.Name + labelKey(s.Labels)
				if seen[k] {
					t.Fatalf("collected before with the same name and label values: %s", k)
				}
				seen[k] = true
			}
		}
	}
	b, v := nodeB.String(), volume.String()
	if seen[`homelabfs_up{node="`+b+`",volume="`+v+`"}`] {
		t.Fatal("failed node's up must be absent")
	}
	if got := series(fileB, `homelabfs_scrape_success{node="`+b+`",volume="`+v+`"} 0`); len(got) != 1 {
		t.Fatalf("scrape_success for the failed reply: %s", fileB)
	}
}

func TestMergeRejectsBadReplies(t *testing.T) {
	good := reply(t, volume, recovery.Status{Phase: recovery.Serving})
	foreign := reply(t, otherVol, recovery.Status{Phase: recovery.Serving})
	foreign.Volume = uid(0x03)
	cases := map[string]Reply{
		"foreign volume": foreign,
		"label-less":     {Volume: uid(0x03), Exposition: []byte("# HELP homelabfs_up x\n# TYPE homelabfs_up gauge\nhomelabfs_up 1\n")},
		"node label":     {Volume: uid(0x03), Exposition: []byte("# TYPE homelabfs_up gauge\nhomelabfs_up{node=\"n\",volume=\"" + uid(0x03).String() + "\"} 1\n")},
		"type conflict":  {Volume: uid(0x03), Exposition: []byte("# HELP homelabfs_up Liveness of the daemon serving the volume.\n# TYPE homelabfs_up counter\nhomelabfs_up{volume=\"" + uid(0x03).String() + "\"} 1\n")},
		"help conflict":  {Volume: uid(0x03), Exposition: []byte("# HELP homelabfs_up other\n# TYPE homelabfs_up gauge\nhomelabfs_up{volume=\"" + uid(0x03).String() + "\"} 1\n")},
		"bridge family":  {Volume: uid(0x03), Exposition: []byte("# TYPE homelabfs_scrape_success gauge\nhomelabfs_scrape_success{volume=\"" + uid(0x03).String() + "\"} 1\n")},
		"malformed":      {Volume: uid(0x03), Exposition: []byte("homelabfs_up{volume=\"x\"} 1\n")},
	}
	for name, bad := range cases {
		file, rej, err := Merge(nodeA, []Reply{good, bad}, bridgeNow)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(rej) != 1 || rej[0].Volume != bad.Volume {
			t.Errorf("%s: rejections = %v", name, rej)
		}
		v3 := uid(0x03).String()
		if got := series(file, `homelabfs_scrape_success{node="`+nodeA.String()+`",volume="`+bad.Volume.String()+`"} 0`); len(got) != 1 {
			t.Errorf("%s: scrape_success not 0", name)
		}
		if strings.Contains(string(file), `homelabfs_up{node="`+nodeA.String()+`",volume="`+v3) {
			t.Errorf("%s: rejected reply contributed samples", name)
		}
		if got := series(file, `homelabfs_up{node="`+nodeA.String()+`",volume="`+volume.String()+`"}`); len(got) != 1 {
			t.Errorf("%s: the good volume's samples must remain", name)
		}
	}
	if _, _, err := Merge(nodeA, []Reply{good, good}, bridgeNow); err == nil {
		t.Error("two replies for one volume accepted")
	}
}

func TestDecodeAdminReply(t *testing.T) {
	if got, err := DecodeAdminReply([]byte(`{"version":1,"exposition":"x\n"}`)); err != nil || got != "x\n" {
		t.Fatalf("decode: %q %v", got, err)
	}
	for _, bad := range []string{`{"version":2,"exposition":""}`, `{"version":1,"exposition":"","extra":1}`, `{"version":1}` + " junk", `{"version":1,"exposition":"` + strings.Repeat("a", MaxReplyBytes) + `"}`} {
		if _, err := DecodeAdminReply([]byte(bad)); err == nil {
			t.Errorf("accepted %.60q", bad)
		}
	}
}

func TestWriteTextfileReplacesAtomically(t *testing.T) {
	dir := t.TempDir()
	for _, body := range []string{"# TYPE a gauge\na 1\n", "# TYPE a gauge\na 2\n"} {
		if err := WriteTextfile(dir, nodeA, []byte(body)); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(dir, BridgeFileName(nodeA)))
		if err != nil || string(got) != body {
			t.Fatalf("textfile = %q, %v", got, err)
		}
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("temporary files left behind: %v", entries)
	}
	if err := WriteTextfile(filepath.Join(dir, "missing"), nodeA, nil); err == nil {
		t.Fatal("a missing directory must fail")
	}
}
