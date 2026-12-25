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

// upReply is a minimal valid daemon reply for volume v3: the catalog HELP and
// TYPE of homelabfs_up and one sample. Each bad case below changes exactly
// one thing in it.
func upReply(help, typ, labels string, extra string) []byte {
	return []byte("# HELP homelabfs_up " + help + "\n# TYPE homelabfs_up " + typ + "\nhomelabfs_up" + labels + " 1\n" + extra)
}

func TestMergeRejectsBadReplies(t *testing.T) {
	good := reply(t, volume, recovery.Status{Phase: recovery.Serving})
	v3 := uid(0x03)
	vl := `{volume="` + v3.String() + `"}`
	upHelp := catalog[catalogIndex[famUp]].help
	dropHelp := catalog[catalogIndex[famDropped]].help
	ssHelp := catalog[catalogIndex[famScrapeSuccess]].help
	foreign := reply(t, otherVol, recovery.Status{Phase: recovery.Serving})
	foreign.Volume = v3
	cases := []struct {
		name  string
		bad   Reply
		fault Fault
	}{
		{"control: valid", Reply{Volume: v3, Exposition: upReply(upHelp, "gauge", vl, "")}, 0},
		{"failed call", Reply{Volume: v3, Err: errors.New("deadline")}, FaultCall},
		{"malformed", Reply{Volume: v3, Exposition: []byte("homelabfs_up" + vl + " 1\n")}, FaultMalformed},
		{"empty", Reply{Volume: v3, Exposition: nil}, FaultNoUp},
		{"no up", Reply{Volume: v3, Exposition: []byte("# HELP " + famDropped + " " + dropHelp + "\n# TYPE " + famDropped + " counter\n" + famDropped + `{reason="origin_cap",volume="` + v3.String() + "\"} 0\n")}, FaultNoUp},
		{"foreign volume", foreign, FaultVolume},
		{"label-less", Reply{Volume: v3, Exposition: upReply(upHelp, "gauge", "", "")}, FaultVolume},
		{"node label", Reply{Volume: v3, Exposition: upReply(upHelp, "gauge", `{node="n",volume="`+v3.String()+`"}`, "")}, FaultNode},
		{"help conflict", Reply{Volume: v3, Exposition: upReply("other", "gauge", vl, "")}, FaultHelpType},
		// A _total name parses as either type, so only TYPE differs from the
		// good reply's counter.
		{"type conflict", Reply{Volume: v3, Exposition: upReply(upHelp, "gauge", vl,
			"# HELP "+famDropped+" "+dropHelp+"\n# TYPE "+famDropped+" gauge\n"+famDropped+`{reason="origin_cap",volume="`+v3.String()+"\"} 0\n")}, FaultHelpType},
		{"bridge family", Reply{Volume: v3, Exposition: upReply(upHelp, "gauge", vl,
			"# HELP "+famScrapeSuccess+" "+ssHelp+"\n# TYPE "+famScrapeSuccess+" gauge\n"+famScrapeSuccess+vl+" 1\n")}, FaultBridgeFamily},
	}
	for _, fam := range []string{famSupervisorState, famSupervisorUpdate, famSupervisorSpent} {
		if _, ok := catalogIndex[fam]; ok {
			t.Errorf("%s is in the daemon's catalog", fam)
		}
		cases = append(cases, struct {
			name  string
			bad   Reply
			fault Fault
		}{fam, Reply{Volume: v3, Exposition: upReply(upHelp, "gauge", vl, "# HELP "+fam+" x\n# TYPE "+fam+" gauge\n"+fam+vl+" 1\n")}, FaultBridgeFamily})
	}
	for _, c := range cases {
		checkRejected(t, c.name, good, c.bad, c.fault)
	}
	if _, _, err := Merge(nodeA, []Reply{good, good}, bridgeNow); err == nil {
		t.Error("two replies for one volume accepted")
	}
}

// checkRejected merges good with bad and asserts that bad, and only bad, is
// rejected with fault (0: accepted), while the good volume survives.
func checkRejected(t *testing.T, name string, good, bad Reply, fault Fault) {
	t.Helper()
	v3 := bad.Volume
	file, rej, err := Merge(nodeA, []Reply{good, bad}, bridgeNow)
	if err != nil {
		t.Fatalf("%s: Merge failed for the whole node: %v", name, err)
	}
	if fault == 0 {
		if len(rej) != 0 {
			t.Fatalf("%s: rejected %v", name, rej)
		}
		return
	}
	if len(rej) != 1 || rej[0].Volume != v3 || rej[0].Fault != fault {
		t.Errorf("%s: rejections = %+v, want fault %d for %s", name, rej, fault, v3)
		return
	}
	n := nodeA.String()
	if got := series(file, `homelabfs_scrape_success{node="`+n+`",volume="`+v3.String()+`"} 0`); len(got) != 1 {
		t.Errorf("%s: scrape_success not 0", name)
	}
	if strings.Contains(string(file), `volume="`+v3.String()+`"} 1`) || len(series(file, `homelabfs_up{node="`+n+`",volume="`+v3.String())) != 0 {
		t.Errorf("%s: rejected reply contributed samples", name)
	}
	if got := series(file, `homelabfs_up{node="`+n+`",volume="`+volume.String()+`"} 1`); len(got) != 1 {
		t.Errorf("%s: the good volume's samples must remain", name)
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
